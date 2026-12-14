import { useRef, useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  CollapsiblePanel,
  CollapsibleRoot,
  CollapsibleTrigger,
  Input,
  ScreenState,
  StatusPill,
  Switch,
  type ScreenLifecycleState,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  OIDC_PRESETS,
  SsoProvidersApiError,
  defaultCallbackUri,
  normalizeRedirectUris,
  useActivateOidcProviderMutation,
  useCreateOidcProviderMutation,
  useOidcProvidersQuery,
  useTestOidcProviderMutation,
  useUpdateOidcProviderMutation,
  type OidcProvider,
  type OidcProviderCreateRequest,
  type OidcProviderPreset,
  type OidcProviderTestResult,
  type OidcProviderUpdateRequest,
} from './queries';

interface ProviderFormState {
  mode: 'create' | 'edit';
  providerId?: string;
  preset: OidcProviderPreset;
  idp: string;
  issuer: string;
  clientId: string;
  redirectUrisText: string;
  secretRef: string;
  allowedDomainsText: string;
  jitProvision: boolean;
  jitDefaultPlanId: string;
  enabled: boolean;
}

const FIELD_HELP_ROWS: readonly (readonly [string, string, string])[] = [
  [
    'Identity provider slug',
    'Short lowercase slug (e.g. okta, entra, google, fake).',
    'At most one enabled provider per slug per account.',
  ],
  [
    'Issuer URL',
    'Absolute HTTPS OIDC issuer URL (not the /authorize URL).',
    'From your IdP OpenID discovery metadata (/.well-known/openid-configuration).',
  ],
  [
    'Client ID',
    'Relying-party client / application ID matching the token aud claim.',
    'From the IdP application registration.',
  ],
  [
    'Redirect URIs',
    'One callback URL per line. Register the same URL(s) in your IdP.',
    'Defaults to this host /api/v1/auth/sso/callback.',
  ],
  [
    'Secret reference',
    'Optional write-only reference (env:, gsm:, or keychain:). Leave blank for public PKCE.',
    'Never returned by the API or shown after save. Leave blank on edit to preserve existing reference.',
  ],
];

function createBlankForm(): ProviderFormState {
  return {
    mode: 'create',
    preset: 'okta',
    idp: '',
    issuer: '',
    clientId: '',
    redirectUrisText: defaultCallbackUri(),
    secretRef: '',
    allowedDomainsText: '',
    jitProvision: false,
    jitDefaultPlanId: 'free',
    enabled: false,
  };
}

function formFromProvider(provider: OidcProvider): ProviderFormState {
  return {
    mode: 'edit',
    providerId: provider.id,
    preset: provider.provider_preset ?? 'custom',
    idp: provider.idp ?? '',
    issuer: provider.issuer ?? '',
    clientId: provider.client_id ?? '',
    redirectUrisText: normalizeRedirectUris(provider.redirect_uris).join('\n'),
    secretRef: '',
    // allowed_domains / jit_provision / provider_preset are not persisted by the backend yet (G-048).
    allowedDomainsText: '',
    jitProvision: false,
    jitDefaultPlanId: 'free',
    enabled: Boolean(provider.enabled),
  };
}

interface ProbeFeedback {
  providerId: string;
  idp: string;
  ok: boolean;
  httpStatus?: number;
  unreachable?: boolean;
  result?: OidcProviderTestResult;
  errorMessage?: string;
}

export function SsoProvidersRoute() {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const canAdmin = hasPermission('oidc_provider', 'admin');
  const providersQuery = useOidcProvidersQuery(permissionsLoaded && canAdmin);
  const createMutation = useCreateOidcProviderMutation();
  const updateMutation = useUpdateOidcProviderMutation();
  const activateMutation = useActivateOidcProviderMutation();
  const testMutation = useTestOidcProviderMutation();

  // Form epoch prevents stale in-flight mutations from clobbering a newer Create/Edit draft.
  const formEpochRef = useRef(0);
  const probeRequestIdRef = useRef(0);
  const [form, setForm] = useState<ProviderFormState | null>(null);
  const [showSecretInput, setShowSecretInput] = useState(false);
  const [helpOpen, setHelpOpen] = useState(false);
  const [testingProviderId, setTestingProviderId] = useState<string | null>(null);
  const [activatingProviderId, setActivatingProviderId] = useState<string | null>(null);
  const [probeFeedback, setProbeFeedback] = useState<ProbeFeedback | null>(null);
  const [savedNotice, setSavedNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  if (permissionsLoaded && !canAdmin) {
    return (
      <section data-testid="screen-portal-sso" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to configure SSO providers."
          />
        </div>
      </section>
    );
  }

  const providers = providersQuery.data?.items ?? [];

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && !providersQuery.data) {
    lifecycle = 'offline';
  } else if (!permissionsLoaded || (providersQuery.isPending && !providersQuery.data)) {
    lifecycle = 'loading';
  } else if (providersQuery.isError && !providersQuery.data) {
    lifecycle = 'error';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (providers.length === 0) {
    lifecycle = 'empty';
  }

  function openCreateForm() {
    formEpochRef.current += 1;
    setFormError(null);
    setSavedNotice(null);
    setShowSecretInput(false);
    setForm(createBlankForm());
  }

  function openEditForm(provider: OidcProvider) {
    formEpochRef.current += 1;
    setFormError(null);
    setSavedNotice(null);
    setShowSecretInput(false);
    setForm(formFromProvider(provider));
  }

  function closeForm() {
    formEpochRef.current += 1;
    setFormError(null);
    setShowSecretInput(false);
    setForm(null);
  }

  async function handleSave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!form) {
      return;
    }
    setFormError(null);
    setSavedNotice(null);

    const idp = form.idp.trim().toLowerCase();
    const issuer = form.issuer.trim();
    const clientId = form.clientId.trim();
    const redirectUris = form.redirectUrisText
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);
    const secretRef = form.secretRef.trim();

    if (!idp || !issuer || !clientId) {
      setFormError('Identity provider slug, issuer URL, and client ID are required.');
      return;
    }
    if (
      secretRef.length > 0 &&
      !secretRef.startsWith('env:') &&
      !secretRef.startsWith('gsm:') &&
      !secretRef.startsWith('keychain:')
    ) {
      setFormError(
        'Secret reference must use an env:, gsm:, or keychain: prefix (never paste a raw client secret).',
      );
      return;
    }

    const epochAtSubmit = formEpochRef.current;

    try {
      let saved: OidcProvider;
      if (form.mode === 'edit' && form.providerId) {
        // Omit disabled/unpersisted fields (allowed_domains, provider_preset, jit_provision,
        // jit_default_plan_id) so partial-update PATCH preserves any stored values (G-048).
        const body: OidcProviderUpdateRequest = {
          idp,
          issuer,
          client_id: clientId,
          redirect_uris: redirectUris,
          enabled: form.enabled,
          ...(secretRef ? { secret_ref: secretRef } : {}),
        };
        saved = await updateMutation.mutateAsync({ providerId: form.providerId, body });
      } else {
        const body: OidcProviderCreateRequest = {
          idp,
          issuer,
          client_id: clientId,
          redirect_uris: redirectUris,
          enabled: form.enabled,
          ...(secretRef ? { secret_ref: secretRef } : {}),
        };
        saved = await createMutation.mutateAsync(body);
      }

      // Immediately wipe secret input from component memory and close form if still on the same epoch.
      if (formEpochRef.current === epochAtSubmit) {
        setShowSecretInput(false);
        setForm(null);
      }
      setSavedNotice(
        `Saved OIDC provider "${saved.idp ?? idp}". Secret references are write-only and never displayed.`,
      );
    } catch (err) {
      if (formEpochRef.current === epochAtSubmit) {
        if (
          err instanceof SsoProvidersApiError &&
          (err.status === 409 || err.code === 'single_active_idp_conflict')
        ) {
          setFormError(
            `${err.message} Save this provider as inactive first, then click "Set Active" on its row to atomically switch the organization's single active IdP.`,
          );
        } else {
          setFormError(err instanceof Error ? err.message : 'Could not save OIDC provider.');
        }
      }
    }
  }

  async function handleActivateProvider(provider: OidcProvider) {
    const providerId = provider.id ?? '';
    if (!providerId || activatingProviderId !== null) {
      return;
    }
    setActionError(null);
    setSavedNotice(null);
    setActivatingProviderId(providerId);
    try {
      const result = await activateMutation.mutateAsync({ providerId });
      const switchedCount = result.deactivated_ids.length;
      setSavedNotice(
        switchedCount > 0
          ? `Activated "${result.provider.idp ?? providerId}" as the single active IdP (automatically deactivated ${switchedCount} previous ${switchedCount === 1 ? 'provider' : 'providers'}).`
          : `Activated "${result.provider.idp ?? providerId}" as the single active IdP for this organization.`,
      );
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Could not activate OIDC provider.');
    } finally {
      setActivatingProviderId(null);
    }
  }

  async function handleTestProvider(provider: OidcProvider) {
    const providerId = provider.id ?? '';
    if (!providerId || testingProviderId !== null) {
      return;
    }
    const requestId = ++probeRequestIdRef.current;
    setTestingProviderId(providerId);
    setProbeFeedback(null);
    try {
      const result = await testMutation.mutateAsync({ providerId });
      if (probeRequestIdRef.current !== requestId) {
        return;
      }
      setProbeFeedback({
        providerId,
        idp: provider.idp ?? providerId,
        ok: Boolean(result.reachable),
        result,
      });
    } catch (err) {
      if (probeRequestIdRef.current !== requestId) {
        return;
      }
      const isUnreachable503 =
        err instanceof SsoProvidersApiError &&
        (err.status === 503 || err.code === 'upstream_unavailable');
      setProbeFeedback({
        providerId,
        idp: provider.idp ?? providerId,
        ok: false,
        httpStatus: err instanceof SsoProvidersApiError ? err.status : undefined,
        unreachable: isUnreachable503,
        errorMessage: isUnreachable503
          ? `Issuer discovery or JWKS unreachable (HTTP 503): ${err.message}`
          : err instanceof Error
            ? err.message
            : 'OIDC probe failed.',
      });
    } finally {
      if (probeRequestIdRef.current === requestId) {
        setTestingProviderId(null);
      }
    }
  }

  const isSaving = createMutation.isPending || updateMutation.isPending;
  const activeProvider = providers.find((p) => Boolean(p.enabled)) ?? null;

  const providerListView = (
    <Card>
      <CardHeader>
        <div>
          <CardTitle>Configured OIDC connections</CardTitle>
          <CardDescription>
            OIDC only via ssokit. Organizations allow at most one active identity provider at a time; use Set Active to atomically switch providers.
          </CardDescription>
        </div>
      </CardHeader>
      <CardContent>
        <div
          data-testid="sso-single-idp-banner"
          className="mb-3 flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs"
          style={{
            borderColor: activeProvider
              ? 'var(--hugo-identity-indigo)'
              : 'var(--hugo-fill-border)',
            backgroundColor: activeProvider
              ? 'var(--hugo-status-info-surface)'
              : 'var(--hugo-fill-subtle)',
          }}
        >
          <div className="flex flex-wrap items-center gap-2">
            <StatusPill
              tone={activeProvider ? 'ok' : 'warn'}
              label={activeProvider ? 'Single Active IdP' : 'No Active IdP'}
            />
            <span>
              {activeProvider
                ? `Active sign-in provider: "${activeProvider.idp}" (${activeProvider.issuer ?? ''}). Activating another provider will automatically deactivate this one.`
                : 'No identity provider is currently active for SSO sign-in. Click Set Active on a verified provider below.'}
            </span>
          </div>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-sm" data-testid="oidc-provider-list">
            <thead>
              <tr
                className="border-b text-xs uppercase tracking-wide"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  color: 'var(--hugo-ink-muted)',
                }}
              >
                <th className="py-2 pr-4 font-medium">Provider</th>
                <th className="py-2 pr-4 font-medium">Issuer &amp; Client</th>
                <th className="py-2 pr-4 font-medium">Redirect URIs</th>
                <th className="py-2 pr-4 font-medium">Secret</th>
                <th className="py-2 pr-4 font-medium">Status</th>
                <th className="py-2 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody>
              {providers.map((provider) => {
                const pid = provider.id ?? provider.idp ?? '';
                const uris = normalizeRedirectUris(provider.redirect_uris);
                const isTestingThis = testingProviderId === pid && testMutation.isPending;
                const isActivatingThis = activatingProviderId === pid && activateMutation.isPending;
                const isActive = Boolean(provider.enabled);
                return (
                  <tr
                    key={pid}
                    data-testid="oidc-provider-row"
                    data-provider-id={pid}
                    data-provider-active={isActive ? 'true' : 'false'}
                    className="border-b align-top"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: isActive ? 'var(--hugo-status-ok-surface)' : undefined,
                    }}
                  >
                    <td className="py-3 pr-4">
                      <div className="font-mono font-medium">{provider.idp ?? '—'}</div>
                    </td>
                    <td className="py-3 pr-4">
                      <div className="font-mono text-xs break-all">{provider.issuer ?? '—'}</div>
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Client: <span className="font-mono">{provider.client_id ?? '—'}</span>
                      </div>
                      {provider.allowed_domains && provider.allowed_domains.length > 0 && (
                        <div className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                          Domains: {provider.allowed_domains.join(', ')}
                        </div>
                      )}
                    </td>
                    <td className="py-3 pr-4 font-mono text-xs">
                      {uris.length > 0 ? uris.join(', ') : '—'}
                    </td>
                    <td className="py-3 pr-4 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Write-only · hidden
                    </td>
                    <td className="py-3 pr-4">
                      <StatusPill
                        tone={isActive ? 'ok' : 'idle'}
                        label={isActive ? 'Active IdP' : 'Inactive'}
                      />
                    </td>
                    <td className="py-3 text-right">
                      <div className="inline-flex flex-wrap items-center justify-end gap-2">
                        {!isActive && provider.id && (
                          <Button
                            variant="primary"
                            size="sm"
                            data-testid={`sso-activate-${provider.id}`}
                            style={{ paddingInline: '14px' }}
                            disabled={!online || activatingProviderId !== null}
                            onClick={() => void handleActivateProvider(provider)}
                          >
                            {isActivatingThis ? 'Switching…' : 'Set Active'}
                          </Button>
                        )}
                        <Button
                          variant="outline"
                          size="sm"
                          data-testid="oidc-test"
                          style={{ paddingInline: '14px' }}
                          disabled={!online || testingProviderId !== null}
                          onClick={() => void handleTestProvider(provider)}
                        >
                          {isTestingThis ? 'Testing…' : 'Test connection'}
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          data-testid="oidc-edit"
                          style={{ paddingInline: '12px' }}
                          disabled={!online}
                          onClick={() => openEditForm(provider)}
                        >
                          Edit
                        </Button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </CardContent>
    </Card>
  );

  return (
    <section data-testid="screen-portal-sso" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">SSO providers</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Configure OIDC identity providers and verify discovery and JWKS reachability.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Connected' : 'Offline'}
          />
          <PermissionGate require={{ obj: 'oidc_provider', act: 'admin' }}>
            <Button
              variant="primary"
              data-testid="oidc-new"
              disabled={!online}
              onClick={openCreateForm}
            >
              New provider
            </Button>
          </PermissionGate>
        </div>
      </header>

      {savedNotice && (
        <div
          role="status"
          data-testid="oidc-status-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-card)',
          }}
        >
          <StatusPill tone="ok" label="Saved" />
          <span>{savedNotice}</span>
        </div>
      )}

      {actionError && (
        <div
          role="alert"
          data-testid="oidc-action-error"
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

      {probeFeedback && (
        <Card data-testid="oidc-test-result" role={probeFeedback.ok ? 'status' : 'alert'}>
          <CardHeader>
            <div className="flex items-center gap-2">
              <CardTitle>Probe result · {probeFeedback.idp}</CardTitle>
              <StatusPill
                tone={probeFeedback.ok ? 'ok' : 'error'}
                label={probeFeedback.ok ? 'Reachable' : 'Unreachable'}
              />
            </div>
            {probeFeedback.result?.latency_ms !== undefined && (
              <span className="font-mono text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                {probeFeedback.result.latency_ms} ms
              </span>
            )}
          </CardHeader>
          <CardContent>
            {probeFeedback.result ? (
              <div className="flex flex-wrap items-center gap-3 text-xs">
                <StatusPill
                  tone={probeFeedback.result.discovery_reachable ? 'ok' : 'error'}
                  label={
                    probeFeedback.result.discovery_reachable
                      ? 'Discovery OK'
                      : 'Discovery failed'
                  }
                />
                <StatusPill
                  tone={probeFeedback.result.jwks_reachable ? 'ok' : 'error'}
                  label={probeFeedback.result.jwks_reachable ? 'JWKS OK' : 'JWKS failed'}
                />
                {probeFeedback.result.issuer && (
                  <span className="font-mono">{probeFeedback.result.issuer}</span>
                )}
              </div>
            ) : (
              <div className="space-y-2">
                {probeFeedback.unreachable && (
                  <div className="flex flex-wrap items-center gap-2 text-xs">
                    <StatusPill tone="error" label="Discovery failed" />
                    <StatusPill tone="error" label="JWKS failed" />
                    <StatusPill tone="error" label="HTTP 503" />
                  </div>
                )}
                <p className="m-0 text-sm" style={{ color: 'var(--hugo-status-error)' }}>
                  {probeFeedback.errorMessage ?? 'Could not reach issuer discovery or JWKS endpoint.'}
                </p>
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {form && (
        <Card data-testid="oidc-form-card">
          <CardHeader>
            <div>
              <CardTitle>
                {form.mode === 'create' ? 'New OIDC provider' : `Edit provider · ${form.idp}`}
              </CardTitle>
              <CardDescription>
                Register the callback URI with your IdP, save the provider, then run Test connection before enabling.
              </CardDescription>
            </div>
            <Button variant="ghost" size="sm" onClick={closeForm}>
              Cancel
            </Button>
          </CardHeader>
          <CardContent>
            <CollapsibleRoot open={helpOpen} onOpenChange={setHelpOpen} className="mb-3">
              <CollapsibleTrigger
                data-testid="oidc-field-help-toggle"
                className="hugo-focus-ring cursor-pointer border px-2.5 py-1 text-xs font-medium"
                style={{
                  borderRadius: 'var(--hugo-radius-sm)',
                  borderColor: 'var(--hugo-fill-border)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  color: 'var(--hugo-ink-secondary)',
                }}
              >
                {helpOpen ? 'Hide field guide' : 'How to fill in each field'}
              </CollapsibleTrigger>
              <CollapsiblePanel className="mt-2">
                <div
                  className="overflow-x-auto border p-3 text-xs"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-fill-border)',
                  }}
                >
                  <table className="w-full border-collapse text-left">
                    <thead>
                      <tr style={{ color: 'var(--hugo-ink-muted)' }}>
                        <th className="pb-1 pr-3 font-medium">Field</th>
                        <th className="pb-1 pr-3 font-medium">What to put</th>
                        <th className="pb-1 font-medium">Notes</th>
                      </tr>
                    </thead>
                    <tbody>
                      {FIELD_HELP_ROWS.map(([field, what, where]) => (
                        <tr key={field}>
                          <td className="py-1 pr-3 font-medium">{field}</td>
                          <td className="py-1 pr-3">{what}</td>
                          <td className="py-1" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            {where}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </CollapsiblePanel>
            </CollapsibleRoot>

            {formError && (
              <div
                role="alert"
                data-testid="oidc-form-error"
                className="mb-3 flex items-center gap-2 border px-3 py-2 text-sm"
                style={{
                  borderRadius: 'var(--hugo-radius-md)',
                  borderColor: 'var(--hugo-status-error)',
                  backgroundColor: 'var(--hugo-status-error-surface)',
                  color: 'var(--hugo-status-error)',
                }}
              >
                <StatusPill tone="error" label="Validation error" />
                <span>{formError}</span>
              </div>
            )}

            <form onSubmit={(e) => void handleSave(e)} className="space-y-3">
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                <label className="space-y-1 text-xs font-medium">
                  <span className="flex items-center gap-2">
                    <span>Preset</span>
                    <StatusPill tone="warn" label="Not persisted yet" />
                  </span>
                  <select
                    data-testid="oidc-preset"
                    value={form.preset}
                    disabled
                    onChange={(e) =>
                      setForm((prev) =>
                        prev ? { ...prev, preset: e.target.value as OidcProviderPreset } : prev,
                      )
                    }
                    className="hugo-focus-ring w-full border px-3 py-2 text-sm opacity-60"
                    style={{
                      minHeight: 'var(--hugo-control-height-md)',
                      borderRadius: 'var(--hugo-radius-md)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-primary)',
                    }}
                  >
                    {OIDC_PRESETS.map((preset) => (
                      <option key={preset} value={preset}>
                        {preset}
                      </option>
                    ))}
                  </select>
                  <p className="m-0 text-xs font-normal" style={{ color: 'var(--hugo-ink-muted)' }}>
                    Not persisted by the backend yet (G-048); identity provider slug and issuer govern sign-in.
                  </p>
                </label>

                <label className="space-y-1 text-xs font-medium">
                  <span>Identity provider slug</span>
                  <Input
                    required
                    placeholder="okta"
                    data-testid="oidc-idp"
                    value={form.idp}
                    disabled={isSaving}
                    onChange={(e) =>
                      setForm((prev) => (prev ? { ...prev, idp: e.target.value } : prev))
                    }
                  />
                </label>

                <label className="space-y-1 text-xs font-medium">
                  <span>Issuer URL</span>
                  <Input
                    required
                    type="url"
                    placeholder="https://acme.okta.com/oauth2/default"
                    data-testid="oidc-issuer"
                    value={form.issuer}
                    disabled={isSaving}
                    onChange={(e) =>
                      setForm((prev) => (prev ? { ...prev, issuer: e.target.value } : prev))
                    }
                  />
                </label>

                <label className="space-y-1 text-xs font-medium">
                  <span>Client ID</span>
                  <Input
                    required
                    placeholder="hugo-web"
                    data-testid="oidc-client-id"
                    value={form.clientId}
                    disabled={isSaving}
                    onChange={(e) =>
                      setForm((prev) => (prev ? { ...prev, clientId: e.target.value } : prev))
                    }
                  />
                </label>
              </div>

              <label className="block space-y-1 text-xs font-medium">
                <span>Redirect URIs (one URL per line)</span>
                <textarea
                  rows={2}
                  data-testid="oidc-redirect-uris"
                  value={form.redirectUrisText}
                  disabled={isSaving}
                  onChange={(e) =>
                    setForm((prev) =>
                      prev ? { ...prev, redirectUrisText: e.target.value } : prev,
                    )
                  }
                  className="hugo-focus-ring w-full border p-2 font-mono text-xs"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                />
              </label>

              <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                <div className="space-y-1 text-xs font-medium">
                  <label htmlFor="oidc-secret-ref-input" className="block">
                    Secret reference (write-only · optional for PKCE)
                  </label>
                  <div className="flex items-center gap-2">
                    <Input
                      id="oidc-secret-ref-input"
                      type={showSecretInput ? 'text' : 'password'}
                      autoComplete="off"
                      placeholder="env:OIDC_CLIENT_SECRET or gsm:..."
                      data-testid="oidc-secret-ref"
                      value={form.secretRef}
                      disabled={isSaving}
                      onChange={(e) =>
                        setForm((prev) => (prev ? { ...prev, secretRef: e.target.value } : prev))
                      }
                    />
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => setShowSecretInput((v) => !v)}
                    >
                      {showSecretInput ? 'Hide' : 'Show'}
                    </Button>
                  </div>
                  <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                    Write-only: cleared after save and never returned by the API.
                  </p>
                </div>

                <label className="space-y-1 text-xs font-medium">
                  <span className="flex items-center gap-2">
                    <span>Allowed email domains</span>
                    <StatusPill tone="warn" label="Not enforced yet" />
                  </span>
                  <Input
                    placeholder="Not enforced by backend yet (G-048)"
                    data-testid="oidc-allowed-domains"
                    value={form.allowedDomainsText}
                    disabled
                    onChange={(e) =>
                      setForm((prev) =>
                        prev ? { ...prev, allowedDomainsText: e.target.value } : prev,
                      )
                    }
                  />
                  <p className="m-0 text-xs font-normal" style={{ color: 'var(--hugo-ink-muted)' }}>
                    Disabled: backend does not persist or enforce domain restrictions yet (G-048).
                  </p>
                </label>
              </div>

              <div className="flex flex-wrap items-center gap-6 pt-1">
                <Switch
                  data-testid="oidc-enabled-toggle"
                  label="Enabled for sign-in"
                  checked={form.enabled}
                  disabled={isSaving}
                  onCheckedChange={(checked) =>
                    setForm((prev) => (prev ? { ...prev, enabled: checked } : prev))
                  }
                />
                <div className="flex flex-wrap items-center gap-2">
                  <Switch
                    data-testid="oidc-jit-toggle"
                    label="JIT workspace provisioning (not enforced yet)"
                    checked={form.jitProvision}
                    disabled
                    onCheckedChange={(checked) =>
                      setForm((prev) => (prev ? { ...prev, jitProvision: checked } : prev))
                    }
                  />
                  <StatusPill tone="warn" label="Not persisted yet" />
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-end gap-2 pt-2">
                <Button variant="outline" disabled={isSaving} onClick={closeForm}>
                  Cancel
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="oidc-save"
                  disabled={!online || isSaving}
                >
                  {isSaving ? 'Saving…' : 'Save provider'}
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No OIDC providers configured"
        emptyDescription="Click New provider to add an OIDC identity provider."
        errorMessage={
          providersQuery.error instanceof Error
            ? providersQuery.error.message
            : 'Could not load OIDC providers.'
        }
        onRetry={() => void providersQuery.refetch()}
        retryTestId="sso-retry"
      >
        {providers.length > 0 ? providerListView : null}
      </ScreenState>
    </section>
  );
}
