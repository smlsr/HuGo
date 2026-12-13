import { useMemo, useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { InstallCard, type InstallCardPlugin, type InstallConsentAnswer } from '../../components/chat';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  isPluginOfflineError,
  useInstalledPluginsQuery,
  useInstallPluginMutation,
  useRegistryVersionsQuery,
  useSearchRegistryQuery,
  useUninstallPluginMutation,
  useUpdatePluginMutation,
  type PluginInstall,
  type RegistryListing,
  type RegistryPlugin,
  type RegistryVersionSummary,
} from './queries';

type ListingFilter = 'all' | RegistryListing;

const LISTING_OPTIONS: readonly { value: ListingFilter; label: string }[] = [
  { value: 'all', label: 'All tiers' },
  { value: 'first_party', label: 'First-party' },
  { value: 'featured', label: 'Featured' },
  { value: 'community', label: 'Community' },
  { value: 'private', label: 'Private' },
] as const;

export function canonicalInstalledName(rawName: string | undefined): string {
  const trimmed = (rawName ?? '').trim();
  if (!trimmed) return '';
  const slashIdx = trimmed.lastIndexOf('/');
  return slashIdx >= 0 ? trimmed.slice(slashIdx + 1) : trimmed;
}

function readStringArray(rec: Record<string, unknown>, key: string): string[] {
  const val = rec[key];
  if (!Array.isArray(val)) return [];
  return val.filter((v): v is string => typeof v === 'string' && v.trim() !== '').map((v) => v.trim());
}

/**
 * Normalizes a plugin's declared or consented permissions object into deterministic
 * human-readable permission labels for consent cards and permission diffs.
 */
export function extractPermissionList(raw: unknown): string[] {
  if (!raw) return [];
  if (Array.isArray(raw)) {
    return raw.filter((v): v is string => typeof v === 'string' && v.trim() !== '');
  }
  if (typeof raw !== 'object') return [];
  const rec = raw as Record<string, unknown>;
  const out = new Set<string>();

  for (const kind of [...readStringArray(rec, 'actionKinds'), ...readStringArray(rec, 'action_kinds')]) {
    out.add(`action:${kind}`);
  }
  for (const site of readStringArray(rec, 'sites')) {
    out.add(`site:${site}`);
  }
  for (const secret of readStringArray(rec, 'secrets')) {
    out.add(`secret:${secret}`);
  }
  for (const perm of readStringArray(rec, 'permissions')) {
    out.add(perm);
  }
  const scripts = rec.skillScripts;
  if (Array.isArray(scripts)) {
    for (const s of scripts) {
      if (s && typeof s === 'object') {
        const sr = s as Record<string, unknown>;
        const script = typeof sr.script === 'string' ? sr.script : 'script';
        const runtime = typeof sr.runtime === 'string' ? sr.runtime : 'exec';
        out.add(`script:${script} (${runtime})`);
      }
    }
  }
  if (rec.permissions && typeof rec.permissions === 'object' && !Array.isArray(rec.permissions)) {
    for (const nested of extractPermissionList(rec.permissions)) {
      out.add(nested);
    }
  }
  return Array.from(out).sort();
}

export interface PermissionDiff {
  added: string[];
  removed: string[];
  unchanged: string[];
}

export function diffPermissions(
  currentPerms: readonly string[],
  targetPerms: readonly string[],
): PermissionDiff {
  const currentSet = new Set(currentPerms);
  const targetSet = new Set(targetPerms);
  const added = targetPerms.filter((p) => !currentSet.has(p));
  const removed = currentPerms.filter((p) => !targetSet.has(p));
  const unchanged = targetPerms.filter((p) => currentSet.has(p));
  return { added, removed, unchanged };
}

function formatListingLabel(listing: string | undefined): string {
  switch (listing) {
    case 'first_party':
      return 'First-party';
    case 'featured':
      return 'Featured';
    case 'private':
      return 'Private';
    case 'community':
    default:
      return 'Community';
  }
}

export function PluginsRoute() {
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canAdmin = hasPermission('plugin', 'admin');

  const [searchInput, setSearchInput] = useState('');
  const [appliedQuery, setAppliedQuery] = useState('');
  const [listingFilter, setListingFilter] = useState<ListingFilter>('all');

  // Install consent modal/card selection
  const [installCandidate, setInstallCandidate] = useState<RegistryPlugin | null>(null);

  // Update permission diff selection
  const [updateTarget, setUpdateTarget] = useState<{
    installed: PluginInstall;
    registryName: string;
  } | null>(null);

  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  const installedQuery = useInstalledPluginsQuery();
  const registryQuery = useSearchRegistryQuery(
    appliedQuery,
    listingFilter === 'all' ? undefined : listingFilter,
  );
  const versionsQuery = useRegistryVersionsQuery(updateTarget?.registryName);

  const installMutation = useInstallPluginMutation();
  const updateMutation = useUpdatePluginMutation();
  const uninstallMutation = useUninstallPluginMutation();

  const installed = installedQuery.data ?? [];
  const registryItems = registryQuery.data ?? [];

  const installedBySlug = useMemo(() => {
    const map = new Map<string, PluginInstall>();
    for (const item of installed) {
      if (item.name) {
        map.set(canonicalInstalledName(item.name), item);
      }
    }
    return map;
  }, [installed]);

  const registryBySlug = useMemo(() => {
    const map = new Map<string, RegistryPlugin>();
    for (const item of registryItems) {
      if (item.name) {
        map.set(canonicalInstalledName(item.name), item);
      }
    }
    return map;
  }, [registryItems]);

  const primaryError = installedQuery.error ?? registryQuery.error;
  let screenState: ScreenLifecycleState = 'ready';
  if (!online && installed.length === 0 && registryItems.length === 0 && !installedQuery.data) {
    screenState = 'offline';
  } else if (installedQuery.isPending && registryQuery.isPending) {
    screenState = 'loading';
  } else if (primaryError) {
    screenState = isPluginOfflineError(primaryError) || !online ? 'offline' : 'error';
  } else if (installed.length === 0 && registryItems.length === 0) {
    screenState = 'empty';
  }

  const handleSearchSubmit = (event: FormEvent) => {
    event.preventDefault();
    setActionError(null);
    setAppliedQuery(searchInput.trim());
  };

  const installCardPlugin = useMemo<InstallCardPlugin | null>(() => {
    if (!installCandidate) return null;
    const version =
      installCandidate.latest_version ?? installCandidate.version ?? '1.0.0';
    const digest =
      installCandidate.digest ??
      installCandidate.versions?.find((v) => !v.revoked)?.digest ??
      'sha256:pending';
    const permissions = extractPermissionList(
      installCandidate.permissions ??
        installCandidate.versions?.find((v) => v.version === version && !v.revoked)?.permissions,
    );
    return {
      name: canonicalInstalledName(installCandidate.name),
      version,
      digest,
      publisher: installCandidate.verified_domain ?? installCandidate.namespace ?? 'publisher',
      signature_ok: Boolean(installCandidate.signature || installCandidate.verified),
      description: installCandidate.description,
      permissions,
    };
  }, [installCandidate]);

  const handleInstallConsent = async (answer: InstallConsentAnswer) => {
    setActionError(null);
    setActionNotice(null);
    if (!installCandidate || !installCardPlugin) return;
    try {
      const installedPlugin = await installMutation.mutateAsync({
        name: answer.name,
        version: answer.version,
        digest: answer.digest,
        publisher: installCardPlugin.publisher,
        signature_ok: installCardPlugin.signature_ok,
        consent: {
          granted: true,
          digest: answer.digest,
          permissions: installCardPlugin.permissions,
        },
      });
      setInstallCandidate(null);
      setActionNotice(
        `Installed ${installedPlugin.name ?? answer.name}@${installedPlugin.version ?? answer.version}.`,
      );
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : 'Unable to install plugin.';
      setActionError(msg);
      throw err;
    }
  };

  const handleOpenUpdateDiff = (plugin: PluginInstall) => {
    if (!plugin.name) return;
    setActionError(null);
    setActionNotice(null);
    const matchingRegistry = registryBySlug.get(canonicalInstalledName(plugin.name));
    setUpdateTarget({
      installed: plugin,
      registryName: matchingRegistry?.name ?? plugin.name,
    });
  };

  const latestUpdateVersion = useMemo<RegistryVersionSummary | null>(() => {
    if (!updateTarget) return null;
    const versions = (versionsQuery.data ?? []).filter((v) => !v.revoked);
    const newer = versions.find((v) => v.version !== updateTarget.installed.version);
    if (newer) return newer;
    const reg = registryBySlug.get(canonicalInstalledName(updateTarget.installed.name));
    if (reg && (reg.latest_version || reg.version) && !reg.revoked) {
      return {
        version: reg.latest_version ?? reg.version ?? updateTarget.installed.version ?? '1.0.0',
        digest: reg.digest ?? updateTarget.installed.digest ?? 'sha256:latest',
        blob_sha: reg.blob_sha ?? '',
        permissions: reg.permissions,
        price_micros: reg.price_micros ?? 0,
        revoked: false,
        published_at: reg.published_at ?? '',
      };
    }
    return versions[0] ?? null;
  }, [updateTarget, versionsQuery.data, registryBySlug]);

  const updatePermissionDiff = useMemo<PermissionDiff | null>(() => {
    if (!updateTarget || !latestUpdateVersion) return null;
    const currentPerms = extractPermissionList(updateTarget.installed.consent);
    const nextPerms = extractPermissionList(latestUpdateVersion.permissions);
    return diffPermissions(currentPerms, nextPerms);
  }, [updateTarget, latestUpdateVersion]);

  const handleConfirmUpdate = async () => {
    if (!updateTarget?.installed.name || !latestUpdateVersion) return;
    setActionError(null);
    setActionNotice(null);
    const pluginName = canonicalInstalledName(updateTarget.installed.name);
    const nextPerms = extractPermissionList(latestUpdateVersion.permissions);
    try {
      const updated = await updateMutation.mutateAsync({
        name: pluginName,
        body: {
          version: latestUpdateVersion.version,
          digest: latestUpdateVersion.digest,
          signature_ok: true,
          consent: {
            granted: true,
            digest: latestUpdateVersion.digest,
            permissions: nextPerms,
          },
        },
      });
      setUpdateTarget(null);
      setActionNotice(
        `Updated ${updated.name ?? pluginName} to ${updated.version ?? latestUpdateVersion.version}.`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to update plugin.');
    }
  };

  const handleRemovePlugin = async (plugin: PluginInstall) => {
    if (!plugin.name) return;
    setActionError(null);
    setActionNotice(null);
    const pluginName = canonicalInstalledName(plugin.name);
    try {
      await uninstallMutation.mutateAsync(pluginName);
      if (updateTarget && canonicalInstalledName(updateTarget.installed.name) === pluginName) {
        setUpdateTarget(null);
      }
      setActionNotice(`Removed plugin "${pluginName}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to remove plugin.');
    }
  };

  const handleRetryAll = () => {
    setActionError(null);
    void installedQuery.refetch();
    void registryQuery.refetch();
  };

  return (
    <section data-testid="screen-plugins" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Plugins &amp; Registry</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Inspect installed signed plugins, search the verified registry, review permission diffs, and manage updates.
          </p>
        </div>

        <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />
      </header>

      {/* Registry search bar */}
      <form
        onSubmit={handleSearchSubmit}
        className="flex flex-wrap items-center gap-2 border p-3"
        style={{
          backgroundColor: 'var(--hugo-surface-card)',
          borderColor: 'var(--hugo-fill-border)',
          borderRadius: 'var(--hugo-radius-lg)',
        }}
      >
        <Input
          aria-label="Search plugin registry"
          data-testid="registry-search-input"
          placeholder="Search plugins by name, publisher, or keyword (e.g. acme-crm)…"
          value={searchInput}
          onChange={(e) => setSearchInput(e.target.value)}
          className="flex-1 min-w-[220px]"
        />
        <select
          aria-label="Filter registry by tier"
          data-testid="registry-listing-filter"
          value={listingFilter}
          onChange={(e) => setListingFilter(e.target.value as ListingFilter)}
          className="hugo-focus-ring border px-2.5 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-fill-subtle)',
            borderColor: 'var(--hugo-fill-border-strong)',
            color: 'var(--hugo-ink-primary)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {LISTING_OPTIONS.map((opt) => (
            <option key={opt.value} value={opt.value}>
              {opt.label}
            </option>
          ))}
        </select>
        <Button
          type="submit"
          variant="primary"
          data-testid="registry-search"
          disabled={!online || registryQuery.isFetching}
        >
          {registryQuery.isFetching ? 'Searching…' : 'Search registry'}
        </Button>
      </form>

      {actionError !== null && (
        <div
          data-testid="plugins-action-error"
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-error-surface)',
            borderColor: 'var(--hugo-status-error)',
            color: 'var(--hugo-status-error)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <span>{actionError}</span>
          <Button size="sm" variant="outline" onClick={handleRetryAll}>
            Retry
          </Button>
        </div>
      )}

      {actionNotice !== null && (
        <div
          data-testid="plugins-action-notice"
          role="status"
          className="border px-3 py-2 text-sm"
          style={{
            backgroundColor: 'var(--hugo-status-ok-surface)',
            borderColor: 'var(--hugo-status-ok)',
            color: 'var(--hugo-status-ok)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          {actionNotice}
        </div>
      )}

      {/* Install Consent Card (reuses InstallCard with data-testid="install-card" & "install-consent") */}
      {installCardPlugin && canAdmin && (
        <div data-testid="plugin-install-consent-drawer">
          <InstallCard
            plugin={installCardPlugin}
            canInstall={online && canAdmin}
            onConsent={handleInstallConsent}
            onDecline={() => {
              setInstallCandidate(null);
              setActionNotice(`Install declined for ${installCardPlugin.name}.`);
            }}
          />
        </div>
      )}

      {/* Update Permission Diff Card */}
      {updateTarget && canAdmin && (
        <Card data-testid="plugin-permission-diff">
          <CardHeader>
            <div>
              <CardTitle>
                Update {updateTarget.installed.name}: {updateTarget.installed.version} →{' '}
                {latestUpdateVersion?.version ?? 'latest'}
              </CardTitle>
              <CardDescription>
                Review permission changes before approving the new signed digest.
              </CardDescription>
            </div>
            <StatusPill
              tone={
                updatePermissionDiff && updatePermissionDiff.added.length > 0 ? 'warn' : 'ok'
              }
              label={
                updatePermissionDiff && updatePermissionDiff.added.length > 0
                  ? `${updatePermissionDiff.added.length} new permissions`
                  : 'No permission escalation'
              }
            />
          </CardHeader>

          <CardContent className="space-y-3 text-xs">
            {versionsQuery.isPending ? (
              <ScreenState state="loading" />
            ) : !latestUpdateVersion ? (
              <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
                No newer non-revoked version found in registry.
              </p>
            ) : (
              <>
                <div className="font-mono" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Target digest: {latestUpdateVersion.digest}
                </div>

                {updatePermissionDiff && (
                  <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
                    <div
                      className="border p-2"
                      style={{
                        borderColor: 'var(--hugo-status-warn)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="font-semibold">Added ({updatePermissionDiff.added.length})</div>
                      {updatePermissionDiff.added.length === 0 ? (
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>None</div>
                      ) : (
                        <ul className="m-0 list-disc pl-4">
                          {updatePermissionDiff.added.map((p) => (
                            <li key={p}>+ {p}</li>
                          ))}
                        </ul>
                      )}
                    </div>

                    <div
                      className="border p-2"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="font-semibold">
                        Removed ({updatePermissionDiff.removed.length})
                      </div>
                      {updatePermissionDiff.removed.length === 0 ? (
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>None</div>
                      ) : (
                        <ul className="m-0 list-disc pl-4">
                          {updatePermissionDiff.removed.map((p) => (
                            <li key={p}>- {p}</li>
                          ))}
                        </ul>
                      )}
                    </div>

                    <div
                      className="border p-2"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      <div className="font-semibold">
                        Unchanged ({updatePermissionDiff.unchanged.length})
                      </div>
                      {updatePermissionDiff.unchanged.length === 0 ? (
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>None</div>
                      ) : (
                        <ul className="m-0 list-disc pl-4">
                          {updatePermissionDiff.unchanged.map((p) => (
                            <li key={p}>{p}</li>
                          ))}
                        </ul>
                      )}
                    </div>
                  </div>
                )}
              </>
            )}
          </CardContent>

          <CardFooter>
            <Button
              variant="primary"
              data-testid="plugin-update-confirm"
              disabled={!latestUpdateVersion || updateMutation.isPending}
              onClick={() => void handleConfirmUpdate()}
            >
              {updateMutation.isPending ? 'Updating…' : 'Approve & update'}
            </Button>
            <Button variant="ghost" onClick={() => setUpdateTarget(null)}>
              Cancel
            </Button>
          </CardFooter>
        </Card>
      )}

      <ScreenState
        state={screenState}
        emptyTitle="No installed plugins or registry results"
        emptyDescription="Search the plugin registry above to browse signed plugins."
        errorMessage={primaryError instanceof Error ? primaryError.message : 'Unable to load plugins.'}
        onRetry={handleRetryAll}
        retryTestId="plugins-retry"
      >
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Installed Plugins */}
          <div className="space-y-3 lg:col-span-5" data-testid="plugins-installed-list">
            <h2 className="m-0 text-base font-semibold">Installed ({installed.length})</h2>
            {installed.length === 0 ? (
              <ScreenState
                state="empty"
                emptyTitle="No plugins installed"
                emptyDescription="Install a verified plugin from the registry."
              />
            ) : (
              installed.map((plugin) => {
                const perms = extractPermissionList(plugin.consent);
                const slug = canonicalInstalledName(plugin.name);
                return (
                  <Card key={plugin.name ?? plugin.digest} data-testid="installed-plugin-card">
                    <CardHeader>
                      <div>
                        <CardTitle>
                          {plugin.name}@{plugin.version}
                        </CardTitle>
                        <CardDescription>
                          Publisher: {plugin.publisher ?? 'unknown'}
                        </CardDescription>
                      </div>
                      <StatusPill
                        tone={plugin.signature_ok ? 'ok' : 'warn'}
                        label={plugin.signature_ok ? 'Signed' : 'Unverified'}
                      />
                    </CardHeader>

                    <CardContent className="space-y-2 text-xs">
                      {plugin.digest && (
                        <div className="font-mono break-all" style={{ color: 'var(--hugo-ink-muted)' }}>
                          {plugin.digest}
                        </div>
                      )}
                      {perms.length > 0 && (
                        <div className="flex flex-wrap gap-1">
                          {perms.map((p) => (
                            <span
                              key={p}
                              className="border px-1.5 py-0.5 font-mono"
                              style={{
                                borderColor: 'var(--hugo-fill-border)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              {p}
                            </span>
                          ))}
                        </div>
                      )}
                    </CardContent>

                    <CardFooter>
                      <PermissionGate require={{ obj: 'plugin', act: 'admin' }}>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="plugin-update"
                          data-plugin-name={slug}
                          disabled={updateMutation.isPending}
                          onClick={() => handleOpenUpdateDiff(plugin)}
                        >
                          Check update
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          data-testid="plugin-remove"
                          data-plugin-name={slug}
                          disabled={uninstallMutation.isPending}
                          onClick={() => void handleRemovePlugin(plugin)}
                        >
                          {uninstallMutation.isPending ? 'Removing…' : 'Remove'}
                        </Button>
                      </PermissionGate>
                    </CardFooter>
                  </Card>
                );
              })
            )}
          </div>

          {/* Registry Results */}
          <div className="space-y-3 lg:col-span-7" data-testid="plugins-registry-list">
            <h2 className="m-0 text-base font-semibold">
              Registry ({registryItems.length})
            </h2>
            {registryQuery.isPending ? (
              <ScreenState state="loading" />
            ) : registryItems.length === 0 ? (
              <ScreenState
                state="empty"
                emptyTitle="No matching plugins in registry"
                emptyDescription="Try clearing the search query or choosing another tier."
              />
            ) : (
              registryItems.map((reg) => {
                const slug = canonicalInstalledName(reg.name);
                const alreadyInstalled = installedBySlug.has(slug);
                const isRevoked = reg.revoked === true;
                const version = reg.latest_version ?? reg.version ?? '1.0.0';
                return (
                  <Card key={reg.name ?? reg.digest} data-testid="registry-plugin-card">
                    <CardHeader>
                      <div>
                        <CardTitle>
                          {reg.name}@{version}
                        </CardTitle>
                        <CardDescription>
                          {reg.description ?? 'Signed HuGo plugin package.'}
                        </CardDescription>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <StatusPill tone="info" label={formatListingLabel(reg.listing)} />
                        {reg.verified && (
                          <StatusPill
                            tone="ok"
                            label={
                              reg.verified_domain
                                ? `Verified (${reg.verified_domain})`
                                : 'Verified publisher'
                            }
                          />
                        )}
                        {isRevoked && <StatusPill tone="error" label="Revoked" />}
                        {alreadyInstalled && <StatusPill tone="ok" label="Installed" />}
                      </div>
                    </CardHeader>

                    <CardContent className="space-y-1 text-xs">
                      {reg.digest && (
                        <div className="font-mono break-all" style={{ color: 'var(--hugo-ink-muted)' }}>
                          Digest: {reg.digest}
                        </div>
                      )}
                      {isRevoked && reg.reason && (
                        <div style={{ color: 'var(--hugo-status-error)' }}>
                          Revocation reason: {reg.reason}
                        </div>
                      )}
                    </CardContent>

                    <CardFooter>
                      <PermissionGate require={{ obj: 'plugin', act: 'admin' }}>
                        <Button
                          size="sm"
                          variant="primary"
                          data-testid="plugin-install"
                          data-plugin-name={slug}
                          disabled={isRevoked || alreadyInstalled || !online}
                          onClick={() => {
                            setActionError(null);
                            setInstallCandidate(reg);
                          }}
                        >
                          {alreadyInstalled
                            ? 'Installed'
                            : isRevoked
                              ? 'Revoked'
                              : 'Install'}
                        </Button>
                      </PermissionGate>
                    </CardFooter>
                  </Card>
                );
              })
            )}
          </div>
        </div>
      </ScreenState>
    </section>
  );
}

export default PluginsRoute;
