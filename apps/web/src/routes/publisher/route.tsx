import { useEffect, useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { PermissionGate, useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  REGISTRY_LISTINGS,
  publisherScopeKey,
  useAddPublisherKeyMutation,
  useClaimPublisherMutation,
  usePublishPluginMutation,
  usePublisherWorkspaceQuery,
  useRevokeVersionMutation,
  type RegistryListing,
  type RegistryPlugin,
} from './queries';

interface PendingDnsChallenge {
  namespace: string;
  domain: string;
  txtHost: string;
  txtValue: string;
}

export function PublisherRoute() {
  const auth = useAuth();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission, hasAnyPermission } = usePermissions();
  const authScope = publisherScopeKey(auth.user?.accountId, auth.user?.id);

  const canView = hasAnyPermission([
    { obj: 'registry', act: 'read' },
    { obj: 'registry', act: 'write' },
    { obj: 'registry', act: 'admin' },
  ]);
  const canAdmin = hasPermission('registry', 'admin');
  const canWrite = hasPermission('registry', 'write');

  const workspaceQuery = usePublisherWorkspaceQuery(permissionsLoaded && canView);
  const claimMutation = useClaimPublisherMutation();
  const addKeyMutation = useAddPublisherKeyMutation();
  const publishMutation = usePublishPluginMutation();
  const revokeMutation = useRevokeVersionMutation();

  // Claim / domain verification form
  const [namespaceInput, setNamespaceInput] = useState('');
  const [domainInput, setDomainInput] = useState('');
  const [pendingChallenge, setPendingChallenge] = useState<PendingDnsChallenge | null>(null);

  // Signing key form
  const [publicKeyInput, setPublicKeyInput] = useState('');

  // Publish upload form
  const [bundleInput, setBundleInput] = useState('');
  const [blobShaInput, setBlobShaInput] = useState('');
  const [signatureInput, setSignatureInput] = useState('');
  const [descriptionInput, setDescriptionInput] = useState('');
  const [listingInput, setListingInput] = useState<RegistryListing>('community');

  // Revoke reason & pending tracker
  const [revokeReason, setRevokeReason] = useState('Superseded by security release');
  const [revokingKey, setRevokingKey] = useState<string | null>(null);

  const [notice, setNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    setPendingChallenge(null);
    setNotice(null);
    setActionError(null);
  }, [authScope]);

  if (permissionsLoaded && !canView) {
    return (
      <section data-testid="screen-portal-publisher" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view the publisher console."
          />
        </div>
      </section>
    );
  }

  const publisher = workspaceQuery.data?.publisher ?? null;
  const plugins = workspaceQuery.data?.plugins ?? [];
  const versionsByPlugin = workspaceQuery.data?.versionsByPlugin ?? {};

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !workspaceQuery.data) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (workspaceQuery.isPending && !workspaceQuery.data)) {
    lifecycle = 'loading';
  } else if (workspaceQuery.isError && !workspaceQuery.data) {
    lifecycle = 'error';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (!publisher) {
    lifecycle = 'empty';
  }

  function applyClaimOutcome(
    claimed: RegistryPlugin,
    fallbackNamespace: string,
    submittedDomain: string,
  ) {
    const resolvedNamespace = claimed.namespace ?? fallbackNamespace;
    if (claimed.verification_txt_host && claimed.verification_txt_value) {
      const challengeDomain = claimed.verification_domain ?? submittedDomain;
      setPendingChallenge({
        namespace: resolvedNamespace,
        domain: challengeDomain,
        txtHost: claimed.verification_txt_host,
        txtValue: claimed.verification_txt_value,
      });
      setNotice(
        `Namespace "${resolvedNamespace}" saved; DNS TXT verification pending for ${challengeDomain || 'your domain'}. Publish the TXT record below and verify.`,
      );
      return;
    }
    if (
      claimed.verified &&
      (!submittedDomain ||
        (claimed.verified_domain ?? '').toLowerCase() === submittedDomain.toLowerCase())
    ) {
      setPendingChallenge(null);
      setNotice(
        `Publisher namespace "${resolvedNamespace}" verified${claimed.verified_domain ? ` (${claimed.verified_domain})` : ''}.`,
      );
      return;
    }
    setPendingChallenge(null);
    setNotice(`Publisher namespace "${resolvedNamespace}" claimed.`);
  }

  async function handleClaim(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setNotice(null);

    const ns = (namespaceInput.trim() || publisher?.namespace || '').toLowerCase();
    const submittedDomain = domainInput.trim().toLowerCase();
    if (!ns) {
      setActionError('Enter a lowercase publisher namespace (for example "acme").');
      return;
    }
    try {
      const claimed = await claimMutation.mutateAsync({
        namespace: ns,
        ...(submittedDomain ? { domain: submittedDomain } : {}),
      });
      setNamespaceInput('');
      applyClaimOutcome(claimed, ns, submittedDomain);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not claim namespace.');
    }
  }

  async function handleVerifyChallengeNow(challenge: PendingDnsChallenge) {
    setActionError(null);
    setNotice(null);
    try {
      const claimed = await claimMutation.mutateAsync({
        namespace: challenge.namespace,
        ...(challenge.domain ? { domain: challenge.domain } : {}),
        verify_domain: true,
      });
      applyClaimOutcome(claimed, challenge.namespace, challenge.domain);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : 'DNS TXT record verification failed.',
      );
    }
  }

  async function handleAddKey(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setNotice(null);

    const publisherId = publisher?.publisher_id ?? '';
    const pk = publicKeyInput.trim();
    if (!publisherId || !pk) {
      setActionError('Provide an Ed25519 public key (PKIX PEM, raw base64, or 64-char hex).');
      return;
    }
    try {
      const updated = await addKeyMutation.mutateAsync({
        publisherId,
        body: { public_key: pk },
      });
      setPublicKeyInput('');
      setNotice(
        `Registered signing key ${updated.key?.fingerprint ?? updated.key_id ?? ''}.`.trim(),
      );
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not register signing key.');
    }
  }

  async function handlePublish(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setActionError(null);
    setNotice(null);

    const sig = signatureInput.trim();
    const bundle = bundleInput.trim();
    const blobSha = blobShaInput.trim();
    if (!sig || (!bundle && !blobSha)) {
      setActionError('Provide a signed bundle (base64) or blob SHA-256 along with its Ed25519 signature.');
      return;
    }

    try {
      const published = await publishMutation.mutateAsync({
        signature: sig,
        ...(bundle ? { bundle } : {}),
        ...(blobSha ? { blob_sha: blobSha } : {}),
        ...(publisher?.namespace ? { namespace: publisher.namespace } : {}),
        listing: listingInput,
        ...(descriptionInput.trim() ? { description: descriptionInput.trim() } : {}),
      });
      setBundleInput('');
      setBlobShaInput('');
      setSignatureInput('');
      setDescriptionInput('');
      setNotice(
        `Published ${published.name ?? 'plugin'} v${published.version ?? 'latest'}.`,
      );
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not publish plugin release.');
    }
  }

  async function handleRevoke(pluginName: string, version: string) {
    if (revokingKey !== null) {
      return;
    }
    setActionError(null);
    setNotice(null);
    const trackingId = `${pluginName}@${version}`;
    setRevokingKey(trackingId);
    try {
      await revokeMutation.mutateAsync({
        name: pluginName,
        version,
        body: { ...(revokeReason.trim() ? { reason: revokeReason.trim() } : {}) },
      });
      setNotice(`Revoked ${pluginName} v${version}.`);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not revoke version.');
    } finally {
      setRevokingKey(null);
    }
  }

  function renderVersionsForPlugin(plugin: RegistryPlugin) {
    const name = plugin.name ?? 'unnamed';
    const versions = versionsByPlugin[name] ?? [];

    return (
      <div
        key={name}
        data-testid="publisher-plugin-card"
        className="space-y-2 border p-3"
        style={{
          borderRadius: 'var(--hugo-radius-md)',
          borderColor: 'var(--hugo-fill-border)',
        }}
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="font-mono text-sm font-semibold">{name}</div>
            {plugin.description && (
              <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                {plugin.description}
              </div>
            )}
          </div>
          <div className="flex items-center gap-2">
            <StatusPill tone="info" label={plugin.listing ?? 'community'} />
            {plugin.latest_version && (
              <StatusPill tone="ok" label={`Latest v${plugin.latest_version}`} />
            )}
          </div>
        </div>

        {versions.length === 0 ? (
          <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
            No published versions listed yet.
          </p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr
                  className="border-b uppercase tracking-wide"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    color: 'var(--hugo-ink-muted)',
                  }}
                >
                  <th className="py-1.5 pr-3 font-medium">Version</th>
                  <th className="py-1.5 pr-3 font-medium">Digest</th>
                  <th className="py-1.5 pr-3 font-medium">Status</th>
                  {canAdmin && <th className="py-1.5 text-right font-medium">Action</th>}
                </tr>
              </thead>
              <tbody>
                {versions.map((ver) => {
                  const vStr = ver.version ?? '0.0.0';
                  const key = `${name}@${vStr}`;
                  const isRevoked = Boolean(ver.revoked);
                  const isRevoking = revokingKey === key && revokeMutation.isPending;

                  return (
                    <tr
                      key={key}
                      data-testid="publisher-version-row"
                      data-version={vStr}
                      className="border-b"
                      style={{ borderColor: 'var(--hugo-fill-border)' }}
                    >
                      <td className="py-2 pr-3 font-mono font-medium">v{vStr}</td>
                      <td className="py-2 pr-3 font-mono">{ver.digest ?? ver.blob_sha ?? '—'}</td>
                      <td className="py-2 pr-3">
                        <StatusPill
                          tone={isRevoked ? 'error' : 'ok'}
                          label={isRevoked ? 'Revoked' : 'Active'}
                        />
                      </td>
                      {canAdmin && (
                        <td className="py-2 text-right">
                          {isRevoked ? (
                            <span style={{ color: 'var(--hugo-ink-muted)' }}>
                              {ver.reason ?? 'Revoked'}
                            </span>
                          ) : (
                            <Button
                              variant="danger"
                              size="sm"
                              data-testid="version-revoke"
                              disabled={!online || revokingKey !== null}
                              onClick={() => void handleRevoke(name, vStr)}
                            >
                              {isRevoking ? 'Revoking…' : 'Revoke'}
                            </Button>
                          )}
                        </td>
                      )}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
    );
  }

  const activeChallenge: PendingDnsChallenge | null = publisher
    ? publisher.verification_txt_host && publisher.verification_txt_value
      ? {
          namespace: publisher.namespace ?? '',
          domain: publisher.verification_domain ?? '',
          txtHost: publisher.verification_txt_host,
          txtValue: publisher.verification_txt_value,
        }
      : pendingChallenge &&
          pendingChallenge.namespace === publisher.namespace &&
          (pendingChallenge.domain === '' ||
            (publisher.verified_domain ?? '').toLowerCase() !==
              pendingChallenge.domain.toLowerCase())
        ? pendingChallenge
        : null
    : null;

  const publisherDetailView = publisher ? (
    <div className="space-y-4">
      <Card data-testid="publisher-profile-card">
        <CardHeader>
          <div>
            <CardTitle>
              Namespace · <span className="font-mono">{publisher.namespace}</span>
            </CardTitle>
            <CardDescription>
              Publisher ID: <span className="font-mono">{publisher.publisher_id}</span>
              {publisher.verified_domain ? ` · Domain: ${publisher.verified_domain}` : ''}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            {publisher.verified && <StatusPill tone="ok" label="Verified" />}
            {activeChallenge ? (
              <StatusPill tone="warn" label="Verification pending" />
            ) : !publisher.verified ? (
              <StatusPill tone="warn" label="Unverified" />
            ) : null}
          </div>
        </CardHeader>
        {activeChallenge && (
          <CardContent>
            <div
              data-testid="publisher-dns-challenge"
              className="flex flex-wrap items-center justify-between gap-2 border p-2.5 text-xs"
              style={{
                borderRadius: 'var(--hugo-radius-sm)',
                borderColor: 'var(--hugo-fill-border)',
                backgroundColor: 'var(--hugo-fill-subtle)',
                color: 'var(--hugo-ink-secondary)',
              }}
            >
              <div className="space-y-1">
                <div className="font-medium" style={{ color: 'var(--hugo-ink-primary)' }}>
                  Pending DNS TXT verification
                  {activeChallenge.domain ? ` for ${activeChallenge.domain}` : ''}
                </div>
                <p className="m-0">
                  Publish TXT record <span className="font-mono">{activeChallenge.txtHost}</span> ={' '}
                  <span className="font-mono">{activeChallenge.txtValue}</span>, then verify DNS.
                </p>
              </div>
              {canAdmin && (
                <Button
                  variant="outline"
                  size="sm"
                  data-testid="publisher-verify-now"
                  disabled={!online || claimMutation.isPending}
                  onClick={() => void handleVerifyChallengeNow(activeChallenge)}
                >
                  {claimMutation.isPending ? 'Verifying…' : 'Verify DNS TXT now'}
                </Button>
              )}
            </div>
          </CardContent>
        )}
      </Card>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <div>
              <CardTitle>Signing keys</CardTitle>
              <CardDescription>
                Ed25519 public keys used to verify published plugin digests.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            {(publisher.keys ?? []).length === 0 ? (
              <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                No signing keys registered yet.
              </p>
            ) : (
              <ul className="m-0 list-none space-y-2 p-0" data-testid="publisher-keys-list">
                {(publisher.keys ?? []).map((k) => (
                  <li
                    key={k.id}
                    data-testid="publisher-key-row"
                    className="flex flex-wrap items-center justify-between gap-2 border p-2 text-xs"
                    style={{
                      borderRadius: 'var(--hugo-radius-sm)',
                      borderColor: 'var(--hugo-fill-border)',
                    }}
                  >
                    <div className="min-w-0">
                      <div className="font-mono font-medium break-all">{k.fingerprint}</div>
                      <div className="font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                        Key ID: {k.id}
                      </div>
                    </div>
                    <StatusPill
                      tone={k.revoked ? 'error' : 'ok'}
                      label={k.revoked ? 'Revoked' : 'Active'}
                    />
                  </li>
                ))}
              </ul>
            )}

            <PermissionGate require={{ obj: 'registry', act: 'admin' }}>
              <form onSubmit={(e) => void handleAddKey(e)} className="space-y-2 pt-2">
                <label className="block space-y-1 text-xs font-medium">
                  <span>Add Ed25519 public key (PKIX PEM, raw base64, or 64-char hex)</span>
                  <textarea
                    required
                    rows={4}
                    placeholder={'-----BEGIN PUBLIC KEY-----\n...\n-----END PUBLIC KEY----- or 32-byte base64 / 64-char hex'}
                    data-testid="publisher-key-input"
                    value={publicKeyInput}
                    disabled={!online || addKeyMutation.isPending}
                    onChange={(e) => setPublicKeyInput(e.target.value)}
                    className="hugo-focus-ring w-full border p-2 font-mono text-xs"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  />
                </label>
                <Button
                  type="submit"
                  variant="outline"
                  data-testid="publisher-key-add"
                  disabled={!online || addKeyMutation.isPending}
                >
                  {addKeyMutation.isPending ? 'Adding key…' : 'Add signing key'}
                </Button>
              </form>
            </PermissionGate>
          </CardContent>
        </Card>

        <PermissionGate require={{ obj: 'registry', act: 'write' }}>
          <Card>
            <CardHeader>
              <div>
                <CardTitle>Publish plugin release</CardTitle>
                <CardDescription>
                  Upload a signed `.hugoplugin` bundle (base64) or reference an uploaded blob SHA-256.
                </CardDescription>
              </div>
            </CardHeader>
            <CardContent>
              <form onSubmit={(e) => void handlePublish(e)} className="space-y-2.5">
                <label className="block space-y-1 text-xs font-medium">
                  <span>Bundle archive (base64) or leave blank to use Blob SHA</span>
                  <Input
                    placeholder="Base64-encoded .hugoplugin tar.zst"
                    data-testid="publish-bundle-input"
                    value={bundleInput}
                    disabled={!online || publishMutation.isPending}
                    onChange={(e) => setBundleInput(e.target.value)}
                  />
                </label>
                <label className="block space-y-1 text-xs font-medium">
                  <span>Blob SHA-256 (optional if bundle supplied)</span>
                  <Input
                    placeholder="64-character hex SHA-256"
                    data-testid="publish-blob-sha-input"
                    value={blobShaInput}
                    disabled={!online || publishMutation.isPending}
                    onChange={(e) => setBlobShaInput(e.target.value)}
                  />
                </label>
                <label className="block space-y-1 text-xs font-medium">
                  <span>Ed25519 signature (base64, 128-char hex, or JSON envelope)</span>
                  <Input
                    required
                    placeholder="Base64 64-byte signature, 128-char hex, or JSON SignatureEnvelope"
                    data-testid="publish-signature-input"
                    value={signatureInput}
                    disabled={!online || publishMutation.isPending}
                    onChange={(e) => setSignatureInput(e.target.value)}
                  />
                </label>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <label className="space-y-1 text-xs font-medium">
                    <span>Listing tier</span>
                    <select
                      data-testid="publish-listing-select"
                      value={listingInput}
                      disabled={!online || publishMutation.isPending}
                      onChange={(e) => setListingInput(e.target.value as RegistryListing)}
                      className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                      style={{
                        minHeight: 'var(--hugo-control-height-md)',
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        backgroundColor: 'var(--hugo-fill-subtle)',
                        color: 'var(--hugo-ink-primary)',
                      }}
                    >
                      {REGISTRY_LISTINGS.map((tier) => (
                        <option key={tier} value={tier}>
                          {tier}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="space-y-1 text-xs font-medium">
                    <span>Description (optional)</span>
                    <Input
                      placeholder="CRM export & sync tools"
                      data-testid="publish-description-input"
                      value={descriptionInput}
                      disabled={!online || publishMutation.isPending}
                      onChange={(e) => setDescriptionInput(e.target.value)}
                    />
                  </label>
                </div>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="publish-upload"
                  disabled={!online || publishMutation.isPending}
                >
                  {publishMutation.isPending ? 'Publishing…' : 'Publish release'}
                </Button>
              </form>
            </CardContent>
          </Card>
        </PermissionGate>
      </div>

      <Card>
        <CardHeader>
          <div>
            <CardTitle>Published plugins &amp; versions</CardTitle>
            <CardDescription>
              Active and revoked versions published under `{publisher.namespace}`.
            </CardDescription>
          </div>
          {canAdmin && (
            <label className="flex items-center gap-2 text-xs">
              <span>Revoke reason</span>
              <Input
                data-testid="version-revoke-reason"
                value={revokeReason}
                onChange={(e) => setRevokeReason(e.target.value)}
                className="w-56"
              />
            </label>
          )}
        </CardHeader>
        <CardContent className="space-y-3">
          {plugins.length === 0 ? (
            <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
              No plugins published under this namespace yet.
            </p>
          ) : (
            plugins.map((plugin) => renderVersionsForPlugin(plugin))
          )}
        </CardContent>
      </Card>
    </div>
  ) : null;

  return (
    <section data-testid="screen-portal-publisher" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Publisher console</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Claim a publisher namespace, manage Ed25519 signing keys, publish signed plugin bundles, and revoke releases.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Connected' : 'Offline'}
          />
          {!canAdmin && !canWrite && permissionsLoaded && (
            <StatusPill tone="info" label="Read-only" />
          )}
        </div>
      </header>

      {notice && (
        <div
          role="status"
          data-testid="publisher-status-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-card)',
          }}
        >
          <StatusPill tone="ok" label="Success" />
          <span>{notice}</span>
        </div>
      )}

      {actionError && (
        <div
          role="alert"
          data-testid="publisher-error-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-status-error)',
            backgroundColor: 'var(--hugo-status-error-surface)',
            color: 'var(--hugo-status-error)',
          }}
        >
          <StatusPill tone="error" label="Action failed" />
          <span>{actionError}</span>
        </div>
      )}

      <PermissionGate require={{ obj: 'registry', act: 'admin' }}>
        <Card>
          <CardHeader>
            <div>
              <CardTitle>
                {publisher ? 'Verify publisher domain' : 'Claim publisher namespace'}
              </CardTitle>
              <CardDescription>
                Claim a unique lowercase namespace and optionally verify domain ownership via DNS TXT.
              </CardDescription>
            </div>
          </CardHeader>
          <CardContent>
            <form
              onSubmit={(e) => void handleClaim(e)}
              className="grid grid-cols-1 gap-3 md:grid-cols-3 md:items-end"
            >
              <label className="space-y-1 text-xs font-medium">
                <span>Namespace</span>
                <Input
                  required={!publisher}
                  placeholder={publisher?.namespace ?? 'acme'}
                  data-testid="publisher-namespace-input"
                  value={namespaceInput}
                  disabled={!online || claimMutation.isPending}
                  onChange={(e) => setNamespaceInput(e.target.value)}
                />
              </label>
              <label className="space-y-1 text-xs font-medium">
                <span>Domain (optional)</span>
                <Input
                  placeholder={publisher?.verified_domain ?? 'acme.test'}
                  data-testid="publisher-domain-input"
                  value={domainInput}
                  disabled={!online || claimMutation.isPending}
                  onChange={(e) => setDomainInput(e.target.value)}
                />
              </label>
              <div>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="publisher-claim"
                  disabled={!online || claimMutation.isPending}
                  className="w-full"
                >
                  {claimMutation.isPending
                    ? 'Claiming…'
                    : publisher
                      ? 'Update / Verify namespace'
                      : 'Claim namespace'}
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      </PermissionGate>

      <ScreenState
        state={lifecycle}
        emptyTitle="No publisher namespace claimed yet"
        emptyDescription="Claim a publisher namespace above to register signing keys and publish plugin bundles."
        errorMessage={
          workspaceQuery.error instanceof Error
            ? workspaceQuery.error.message
            : 'Could not load publisher console.'
        }
        onRetry={() => void workspaceQuery.refetch()}
        retryTestId="publisher-retry"
      >
        {publisherDetailView}
      </ScreenState>
    </section>
  );
}
