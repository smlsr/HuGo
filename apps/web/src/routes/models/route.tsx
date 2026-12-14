import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { Link } from '@tanstack/react-router';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  DialogContent,
  DialogRoot,
  Input,
  ScreenState,
  SecretInfoPopover,
  StatusPill,
  type ScreenLifecycleState,
  type SecretInfoDetails,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  useApiKeysQuery,
  useBillingBalanceQuery,
  useConnectEngineMutation,
  useCreateApiKeyMutation,
  useEngineCredentialsQuery,
  useInferenceModelsQuery,
  useRevokeApiKeyMutation,
  type Credential,
  type EngineProviderId,
  type GoogleEngineMode,
  type InferenceModel,
} from './queries';

interface EngineMeta {
  readonly id: EngineProviderId;
  readonly name: string;
  readonly badge: string;
  readonly secretKey: string;
  readonly keyEnvHint: string;
  readonly supportsBaseUrl: boolean;
  readonly defaultBaseUrl?: string;
  readonly secretInfo: SecretInfoDetails;
}

const ENGINE_CATALOG: readonly EngineMeta[] = [
  {
    id: 'anthropic',
    name: 'Anthropic',
    badge: 'Anthropic',
    secretKey: 'ANTHROPIC_API_KEY',
    keyEnvHint: 'ANTHROPIC_API_KEY',
    supportsBaseUrl: false,
    secretInfo: {
      secretKey: 'ANTHROPIC_API_KEY',
      summary:
        'Tenant BYOK Anthropic API key sealed in your account credential vault to run Claude models directly on local:anthropic/* without consuming HuGo Cloud inference credits.',
      consumers: ['hugod', 'hugo-cloud-api'],
      requirement: 'Optional BYOK (per tenant account)',
      howToObtain:
        'Create or rotate an API key in the Anthropic Console (console.anthropic.com/settings/keys) and save it here.',
    },
  },
  {
    id: 'openai',
    name: 'OpenAI',
    badge: 'OpenAI',
    secretKey: 'OPENAI_API_KEY',
    keyEnvHint: 'OPENAI_API_KEY',
    supportsBaseUrl: false,
    secretInfo: {
      secretKey: 'OPENAI_API_KEY',
      summary:
        'Tenant BYOK OpenAI API key sealed in your account credential vault to run OpenAI models directly under local:openai/*.',
      consumers: ['hugod', 'hugo-cloud-api'],
      requirement: 'Optional BYOK (per tenant account)',
      howToObtain:
        'Create or rotate an API key in the OpenAI Platform dashboard (platform.openai.com/api-keys) and save it here.',
    },
  },
  {
    id: 'google',
    name: 'Google Gemini',
    badge: 'Google',
    secretKey: 'GEMINI_API_KEY',
    keyEnvHint: 'GEMINI_API_KEY / Vertex ADC',
    supportsBaseUrl: false,
    secretInfo: {
      secretKey: 'GEMINI_API_KEY',
      summary:
        'Tenant BYOK Google AI Studio API key for Gemini models when using google_ai_studio mode. When using google_vertex mode, bots use Vertex AI Application Default Credentials instead.',
      consumers: ['hugod', 'hugo-cloud-api'],
      requirement: 'Optional BYOK (not required in google_vertex ADC mode)',
      howToObtain:
        'Generate an API key in Google AI Studio (aistudio.google.com/apikey) or switch the Gemini backend selector to Vertex AI ADC.',
    },
  },
  {
    id: 'xai',
    name: 'xAI (Grok)',
    badge: 'xAI',
    secretKey: 'XAI_API_KEY',
    keyEnvHint: 'XAI_API_KEY',
    supportsBaseUrl: true,
    defaultBaseUrl: 'https://api.x.ai/v1',
    secretInfo: {
      secretKey: 'XAI_API_KEY',
      summary:
        'Tenant BYOK xAI API key sealed in your account credential vault to run Grok models directly via https://api.x.ai/v1 under local:xai/*.',
      consumers: ['hugod', 'hugo-cloud-api'],
      requirement: 'Optional BYOK (per tenant account)',
      howToObtain:
        'Create or rotate an API key in the xAI Console (console.x.ai) and save it here.',
    },
  },
  {
    id: 'compat',
    name: 'OpenAI-compatible',
    badge: 'Compatible',
    secretKey: 'OPENAI_COMPAT_API_KEY',
    keyEnvHint: 'OPENAI_COMPAT_API_KEY',
    supportsBaseUrl: true,
    defaultBaseUrl: 'https://api.example.com/v1',
    secretInfo: {
      secretKey: 'OPENAI_COMPAT_API_KEY',
      summary:
        'Tenant BYOK bearer key for a custom OpenAI-compatible inference endpoint (such as vLLM, Ollama gateway, or an internal enterprise LLM proxy).',
      consumers: ['hugod', 'hugo-cloud-api'],
      requirement: 'Optional BYOK (per tenant account)',
      howToObtain:
        'Obtain the bearer token from your custom OpenAI-compatible provider and supply its /v1 base URL below.',
    },
  },
];

type ProviderFilter = 'all' | 'hugo' | 'anthropic' | 'openai' | 'google' | 'xai' | 'compat';

const PROVIDER_FILTERS: readonly { readonly id: ProviderFilter; readonly label: string }[] = [
  { id: 'all', label: 'All providers' },
  { id: 'hugo', label: 'HUGO' },
  { id: 'anthropic', label: 'Anthropic' },
  { id: 'openai', label: 'OpenAI' },
  { id: 'google', label: 'Google' },
  { id: 'xai', label: 'xAI' },
  { id: 'compat', label: 'Compatible' },
];

const DEFAULT_API_KEY_SCOPES = ['inference:use', 'bot:read'];

function providerBadgeLabel(provider: InferenceModel['provider']): string {
  switch (provider) {
    case 'hugo':
      return 'HUGO';
    case 'anthropic':
      return 'Anthropic';
    case 'openai':
      return 'OpenAI';
    case 'google':
    case 'vertex':
      return 'Google';
    case 'xai':
      return 'xAI';
    case 'compat':
      return 'Compatible';
    default: {
      const _exhaustive: never = provider;
      return _exhaustive;
    }
  }
}

function canonicalModelRef(model: InferenceModel): { ref: string; scopeLabel: string } {
  if (model.id.startsWith('local:')) {
    return { ref: model.id, scopeLabel: 'Local' };
  }
  if (model.id.startsWith('cloud:')) {
    return { ref: model.id, scopeLabel: 'Cloud' };
  }
  return { ref: `cloud:${model.id}`, scopeLabel: 'Cloud' };
}

function costTierLabel(tier: InferenceModel['cost_tier']): string | null {
  switch (tier) {
    case 'economy':
      return 'Economy';
    case 'standard':
      return 'Standard';
    case 'flagship':
      return 'Flagship';
    case 'unlimited':
      return 'Unlimited';
    case undefined:
      return null;
    default: {
      const _exhaustive: never = tier;
      return _exhaustive;
    }
  }
}

function formatContextWindow(tokens: number | undefined): string {
  if (!tokens || tokens <= 0) return '—';
  if (tokens >= 1_000_000) {
    const m = tokens / 1_000_000;
    return `${Number.isInteger(m) ? m : m.toFixed(1)}M ctx`;
  }
  return `${Math.round(tokens / 1000)}k ctx`;
}

function formatRateUsd(micros?: number, usd?: number): string {
  const val = typeof micros === 'number' ? micros / 1_000_000 : usd;
  if (typeof val !== 'number' || !Number.isFinite(val)) return '—';
  return `$${val.toFixed(2)}`;
}

function googleModeLabel(mode: GoogleEngineMode): string {
  switch (mode) {
    case 'google_vertex':
      return 'Vertex AI (google_vertex)';
    case 'google_ai_studio':
      return 'AI Studio (google_ai_studio)';
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

function readBalanceSummary(balance: Record<string, unknown> | null): string | null {
  if (!balance) return null;
  const currency = typeof balance.currency === 'string' ? balance.currency.toUpperCase() : 'USD';
  for (const key of ['balance_usd', 'available_usd', 'credits_usd', 'amount_usd'] as const) {
    const value = balance[key];
    if (typeof value === 'number' && Number.isFinite(value)) {
      return `$${value.toFixed(2)} ${currency}`;
    }
  }
  for (const key of ['balance_cents', 'available_cents', 'credits_cents'] as const) {
    const value = balance[key];
    if (typeof value === 'number' && Number.isFinite(value)) {
      return `$${(value / 100).toFixed(2)} ${currency}`;
    }
  }
  if (typeof balance.formatted === 'string' && balance.formatted.trim() !== '') {
    return balance.formatted;
  }
  return 'Balance active';
}

export function ModelsRoute() {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission, hasAnyPermission, hasAllPermissions } = usePermissions();

  const canAccessScreen = hasAnyPermission([
    { obj: 'inference', act: 'use' },
    { obj: 'model_policy', act: 'read' },
    { obj: 'model_profile', act: 'read' },
    { obj: 'api_key', act: 'admin' },
    { obj: 'billing', act: 'read' },
  ]);
  const canUseInference = hasPermission('inference', 'use');
  const canReadBilling = hasPermission('billing', 'read');
  const canAdminApiKeys = hasPermission('api_key', 'admin');
  const canWriteCredentials = hasAllPermissions([
    { obj: 'credential', act: 'write' },
    { obj: 'credential', act: 'admin' },
  ]);
  const canReadCredentials = hasPermission('credential', 'read');

  const modelsQuery = useInferenceModelsQuery(permissionsLoaded && canAccessScreen && canUseInference);
  const balanceQuery = useBillingBalanceQuery(permissionsLoaded && canAccessScreen && canReadBilling);
  const apiKeysQuery = useApiKeysQuery(permissionsLoaded && canAccessScreen && canAdminApiKeys);
  const credentialsQuery = useEngineCredentialsQuery(
    permissionsLoaded && canAccessScreen && canReadCredentials,
  );

  const connectEngineMutation = useConnectEngineMutation();
  const createApiKeyMutation = useCreateApiKeyMutation();
  const revokeApiKeyMutation = useRevokeApiKeyMutation();

  const [providerFilter, setProviderFilter] = useState<ProviderFilter>('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [googleMode, setGoogleMode] = useState<GoogleEngineMode>('google_vertex');
  const [engineDialogOpen, setEngineDialogOpen] = useState(false);
  const [selectedEngine, setSelectedEngine] = useState<EngineProviderId>('xai');
  const [engineApiKey, setEngineApiKey] = useState('');
  const [engineBaseUrl, setEngineBaseUrl] = useState('');
  const [recentEngineCredentials, setRecentEngineCredentials] = useState<
    Partial<Record<EngineProviderId, { credential: Credential; recordedAtGen: number }>>
  >({});
  const [engineNotice, setEngineNotice] = useState<string | null>(null);
  const [engineError, setEngineError] = useState<string | null>(null);

  const [apiKeyName, setApiKeyName] = useState('');
  const [createdSecret, setCreatedSecret] = useState<{ name: string; key: string } | null>(null);
  const [revokingKeyId, setRevokingKeyId] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const models = modelsQuery.data ?? [];
  const apiKeys = apiKeysQuery.data ?? [];
  const credentialItems = credentialsQuery.data?.items ?? [];
  const credentialsFetchGen = credentialsQuery.data?.fetchGeneration ?? 0;
  const engineCredentialsUnavailable =
    canReadCredentials && (credentialsQuery.isPending || credentialsQuery.isError);

  useEffect(() => {
    if (!canReadCredentials || credentialsFetchGen === 0) {
      return;
    }
    setRecentEngineCredentials((prev) => {
      let changed = false;
      const next: Partial<
        Record<EngineProviderId, { credential: Credential; recordedAtGen: number }>
      > = {};
      for (const engine of ENGINE_CATALOG) {
        const entry = prev[engine.id];
        if (!entry) continue;
        if (credentialsFetchGen > entry.recordedAtGen) {
          changed = true;
        } else {
          next[engine.id] = entry;
        }
      }
      return changed ? next : prev;
    });
  }, [canReadCredentials, credentialsFetchGen]);

  const connectedCredentialsByProvider = useMemo(() => {
    const out = new Map<EngineProviderId, Credential>();
    for (const cred of credentialItems) {
      if (cred.revoked_at || cred.scope !== 'account') continue;
      for (const engine of ENGINE_CATALOG) {
        if (cred.name === `engine:${engine.id}`) {
          out.set(engine.id, cred);
          break;
        }
      }
    }
    for (const engine of ENGINE_CATALOG) {
      const entry = recentEngineCredentials[engine.id];
      if (!entry || entry.credential.revoked_at) continue;
      const existing = out.get(engine.id);
      if (!canReadCredentials) {
        out.set(engine.id, entry.credential);
        continue;
      }
      const awaitingPostMutationRefetch = credentialsFetchGen <= entry.recordedAtGen;
      if (
        awaitingPostMutationRefetch &&
        (!existing ||
          (entry.credential.id === existing.id && entry.credential.version >= existing.version))
      ) {
        out.set(engine.id, entry.credential);
      }
    }
    return out;
  }, [canReadCredentials, credentialItems, credentialsFetchGen, recentEngineCredentials]);

  const connectedProviders = useMemo(
    () => new Set<EngineProviderId>(connectedCredentialsByProvider.keys()),
    [connectedCredentialsByProvider],
  );

  const filteredModels = useMemo(() => {
    const needle = searchQuery.trim().toLowerCase();
    return models.filter((model) => {
      if (providerFilter !== 'all') {
        if (providerFilter === 'google') {
          if (model.provider !== 'google' && model.provider !== 'vertex') return false;
        } else if (model.provider !== providerFilter) {
          return false;
        }
      }
      if (!needle) return true;
      return (
        model.id.toLowerCase().includes(needle) ||
        model.display_name.toLowerCase().includes(needle) ||
        model.provider.toLowerCase().includes(needle) ||
        (model.aliases ?? []).some((a) => a.toLowerCase().includes(needle))
      );
    });
  }, [models, providerFilter, searchQuery]);

  const routerEligibleCount = useMemo(
    () => models.filter((m) => m.router_eligible !== false && m.enabled !== false).length,
    [models],
  );

  if (permissionsLoaded && !canAccessScreen) {
    return (
      <section data-testid="screen-models" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view models and inference."
          />
        </div>
      </section>
    );
  }

  const apiKeysOnlyCaller = !canUseInference && canAdminApiKeys;
  let lifecycle: ScreenLifecycleState = 'ready';
  if (
    !permissionsLoaded ||
    (canUseInference && modelsQuery.isPending) ||
    (apiKeysOnlyCaller && apiKeysQuery.isPending)
  ) {
    lifecycle = 'loading';
  } else if (!online) {
    lifecycle = 'offline';
  } else if (
    (canUseInference && modelsQuery.isError) ||
    (apiKeysOnlyCaller && apiKeysQuery.isError)
  ) {
    lifecycle = 'error';
  } else if (canUseInference && models.length === 0) {
    lifecycle = 'empty';
  }

  const openEngineModal = (provider: EngineProviderId) => {
    setSelectedEngine(provider);
    setEngineApiKey('');
    const meta = ENGINE_CATALOG.find((e) => e.id === provider);
    setEngineBaseUrl(meta?.defaultBaseUrl ?? '');
    setEngineError(null);
    setEngineDialogOpen(true);
  };

  const handleConnectEngineSubmit = async (event: FormEvent) => {
    event.preventDefault();
    setEngineError(null);
    setEngineNotice(null);

    if (engineCredentialsUnavailable) {
      setEngineError('Wait for provider credentials to finish loading before saving a key.');
      return;
    }

    const secret = engineApiKey.trim();
    if (!secret) {
      setEngineError('Enter a provider API key to seal into the credential vault.');
      return;
    }

    const meta = ENGINE_CATALOG.find((e) => e.id === selectedEngine);
    const existing = connectedCredentialsByProvider.get(selectedEngine);
    const recordedAtGen = credentialsFetchGen;
    try {
      const saved = await connectEngineMutation.mutateAsync({
        provider: selectedEngine,
        apiKey: secret,
        baseUrl: meta?.supportsBaseUrl ? engineBaseUrl.trim() || undefined : undefined,
        googleMode: selectedEngine === 'google' ? googleMode : undefined,
        existingCredential: existing
          ? { id: existing.id, version: existing.version }
          : undefined,
      });
      setEngineApiKey('');
      setRecentEngineCredentials((prev) => ({
        ...prev,
        [selectedEngine]: { credential: saved, recordedAtGen },
      }));
      setEngineNotice(
        existing
          ? `${meta?.name ?? selectedEngine} engine key rotated.`
          : `${meta?.name ?? selectedEngine} engine connected.`,
      );
      setEngineDialogOpen(false);
    } catch (err) {
      setEngineError(err instanceof Error ? err.message : 'Unable to connect provider engine.');
    }
  };

  const handleCreateApiKey = async (event: FormEvent) => {
    event.preventDefault();
    setActionError(null);
    setCreatedSecret(null);

    const label = apiKeyName.trim() || 'Inference API key';
    try {
      const created = await createApiKeyMutation.mutateAsync({
        name: label,
        scopes: DEFAULT_API_KEY_SCOPES,
      });
      setApiKeyName('');
      if (created.key) {
        setCreatedSecret({ name: created.name, key: created.key });
      }
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to create API key.');
    }
  };

  const handleRevokeApiKey = async (keyId: string) => {
    setActionError(null);
    setRevokingKeyId(keyId);
    try {
      await revokeApiKeyMutation.mutateAsync(keyId);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : 'Unable to revoke API key.');
    } finally {
      setRevokingKeyId(null);
    }
  };

  const selectedEngineMeta =
    ENGINE_CATALOG.find((e) => e.id === selectedEngine) ?? ENGINE_CATALOG[0]!;
  const balanceText = readBalanceSummary(balanceQuery.data ?? null);

  return (
    <section data-testid="screen-models" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Models and inference</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Configure HUGO Inference and provider BYOK engines, inspect model capabilities and
            pricing, and manage tenant API keys.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />
          <Link
            to="/models/profiles"
            data-testid="models-profiles-tab"
            className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
            style={{
              borderColor: 'var(--hugo-fill-border-strong)',
              backgroundColor: 'var(--hugo-fill-control)',
              color: 'var(--hugo-ink-primary)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            Model profiles &amp; governance
          </Link>
          <PermissionGate require={{ obj: 'team_inference', act: 'read' }}>
            <Link
              to="/portal/team-inference"
              data-testid="models-team-inference-link"
              className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              Team / Org Inference &amp; BYOK
            </Link>
          </PermissionGate>
          <PermissionGate require={{ obj: 'user_byok', act: 'read' }}>
            <Link
              to="/settings/models"
              data-testid="models-personal-byok-link"
              className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              Personal BYOK &amp; Bot Models
            </Link>
          </PermissionGate>
        </div>
      </header>

      <Card data-testid="models-policy-banner">
        <CardHeader>
          <div>
            <CardTitle>Model namespace &amp; routing policy</CardTitle>
            <CardDescription>
              Catalog entries use canonical <span className="font-mono">cloud:</span> and{' '}
              <span className="font-mono">local:</span> prefixes · {routerEligibleCount}{' '}
              router-eligible models available.
            </CardDescription>
          </div>
          <StatusPill tone="info" label="Curated policy" />
        </CardHeader>
      </Card>

      {canReadBilling && (
        <Card data-testid="models-balance-card">
          <CardHeader>
            <div>
              <CardTitle>HUGO Inference credit balance</CardTitle>
              <CardDescription>
                {balanceText ?? 'Balance details available on your billing dashboard.'}
              </CardDescription>
            </div>
            <Link
              to="/portal/billing"
              className="hugo-focus-ring underline text-sm"
              style={{ color: 'var(--hugo-identity-teal)' }}
            >
              Manage billing
            </Link>
          </CardHeader>
        </Card>
      )}

      {!canUseInference && !canAdminApiKeys && !canReadBilling && !canReadCredentials && (
        <Card data-testid="models-viewer-notice">
          <CardHeader>
            <div>
              <CardTitle>Read-only governance view</CardTitle>
              <CardDescription>
                Your role can inspect model profiles and account routing governance. Request
                inference, billing, or credential permissions from an admin to view the live catalog
                or manage provider keys.
              </CardDescription>
            </div>
            <StatusPill tone="info" label="Read-only" />
          </CardHeader>
        </Card>
      )}

      {(canReadCredentials || canWriteCredentials) && (
        <Card data-testid="models-engines-card">
        <CardHeader>
          <div>
            <CardTitle>Provider engines (BYOK)</CardTitle>
            <CardDescription>
              Seal provider keys into the tenant credential vault. Keys are write-only and never
              returned to the browser or model context.
            </CardDescription>
          </div>
          <PermissionGate
            require={[
              { obj: 'credential', act: 'write' },
              { obj: 'credential', act: 'admin' },
            ]}
            match="all"
          >
            <Button
              variant="primary"
              size="sm"
              data-testid="engine-add-key"
              disabled={!online || engineCredentialsUnavailable}
              onClick={() => openEngineModal('xai')}
            >
              Connect engine key
            </Button>
          </PermissionGate>
        </CardHeader>
        <CardContent className="space-y-3">
          {canReadCredentials && credentialsQuery.isPending && (
            <p
              data-testid="engines-credentials-loading"
              role="status"
              className="m-0 text-sm"
              style={{ color: 'var(--hugo-ink-secondary)' }}
            >
              Loading provider credential status…
            </p>
          )}

          {canReadCredentials && credentialsQuery.isError && (
            <div
              data-testid="engines-credentials-error"
              role="alert"
              className="flex flex-wrap items-center justify-between gap-2 border p-3"
              style={{
                borderColor: 'var(--hugo-status-error)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              <div className="flex items-center gap-2 text-sm">
                <StatusPill tone="error" label="Load failed" />
                <span>
                  {credentialsQuery.error?.message ?? 'Unable to load provider credentials.'}
                </span>
              </div>
              <Button
                variant="outline"
                size="sm"
                data-testid="engines-credentials-retry"
                onClick={() => void credentialsQuery.refetch()}
              >
                Retry
              </Button>
            </div>
          )}

          {engineNotice && (
            <div
              data-testid="engine-connected-notice"
              role="status"
              className="flex items-center gap-2 text-sm"
            >
              <StatusPill tone="ok" label="Connected" />
              <span>{engineNotice}</span>
            </div>
          )}

          <div className="grid grid-cols-1 gap-3 md:grid-cols-2 lg:grid-cols-3">
            {ENGINE_CATALOG.map((engine) => {
              const connected = connectedProviders.has(engine.id);
              return (
                <div
                  key={engine.id}
                  data-testid={`engine-card-${engine.id}`}
                  className="flex flex-col justify-between gap-3 border p-3"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                >
                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <span className="font-semibold text-sm">{engine.name}</span>
                        <span
                          data-testid={`engine-badge-${engine.id}`}
                          className="border px-1.5 py-0.5 text-xs font-medium"
                          style={{
                            borderColor: 'var(--hugo-fill-border-strong)',
                            borderRadius: 'var(--hugo-radius-sm)',
                            color: 'var(--hugo-ink-secondary)',
                          }}
                        >
                          {engine.badge}
                        </span>
                      </div>
                      <StatusPill
                        data-testid={`engine-status-${engine.id}`}
                        tone={connected ? 'ok' : 'idle'}
                        label={connected ? 'Connected' : 'Not connected'}
                      />
                    </div>
                    <div
                      className="flex items-center gap-1.5 font-mono text-xs"
                      style={{ color: 'var(--hugo-ink-muted)' }}
                    >
                      <span>{engine.keyEnvHint}</span>
                      <SecretInfoPopover info={engine.secretInfo} />
                    </div>
                  </div>

                  {engine.id === 'google' && (
                    <div className="space-y-1.5">
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-medium">Gemini backend</span>
                        <StatusPill
                          data-testid="engine-google-mode-status"
                          tone="info"
                          label={googleModeLabel(googleMode)}
                        />
                      </div>
                      <PermissionGate
                        require={[
                          { obj: 'credential', act: 'write' },
                          { obj: 'credential', act: 'admin' },
                        ]}
                        match="all"
                      >
                        <select
                          data-testid="engine-google-mode-pick"
                          aria-label="Google Gemini backend mode"
                          value={googleMode}
                          disabled={!online}
                          onChange={(e) => setGoogleMode(e.target.value as GoogleEngineMode)}
                          className="hugo-focus-ring w-full border px-3.5 py-2 text-xs"
                          style={{
                            borderRadius: 'var(--hugo-radius-sm)',
                            backgroundColor: 'var(--hugo-fill-subtle)',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            color: 'var(--hugo-ink-primary)',
                          }}
                        >
                          <option value="google_vertex">
                            Vertex AI (ADC / linked credentials)
                          </option>
                          <option value="google_ai_studio">Google AI Studio (API key)</option>
                        </select>
                      </PermissionGate>
                    </div>
                  )}

                  {canWriteCredentials && (
                    <Button
                      variant="outline"
                      size="sm"
                      data-testid={`engine-connect-${engine.id}`}
                      disabled={!online || engineCredentialsUnavailable}
                      onClick={() => openEngineModal(engine.id)}
                    >
                      {connected ? 'Update key' : `Add ${engine.badge} key`}
                    </Button>
                  )}
                </div>
              );
            })}
          </div>
        </CardContent>
      </Card>
      )}

      {actionError && (
        <Card data-testid="models-action-error" role="alert">
          <CardHeader>
            <div className="flex items-center gap-2">
              <StatusPill tone="error" label="Action failed" />
              <span className="text-sm">{actionError}</span>
            </div>
            <Button
              variant="outline"
              size="sm"
              data-testid="models-error-retry"
              onClick={() => {
                setActionError(null);
                void modelsQuery.refetch();
                void apiKeysQuery.refetch();
              }}
            >
              Retry
            </Button>
          </CardHeader>
        </Card>
      )}

      <ScreenState
        state={lifecycle}
        emptyTitle="No inference models available"
        emptyDescription="No models are currently enabled in your catalog."
        errorMessage={
          (canUseInference ? modelsQuery.error?.message : undefined) ??
          (apiKeysOnlyCaller ? apiKeysQuery.error?.message : undefined) ??
          'Unable to load inference model catalog.'
        }
        onRetry={() => {
          if (canUseInference) void modelsQuery.refetch();
          if (apiKeysOnlyCaller) void apiKeysQuery.refetch();
        }}
        retryTestId="models-retry"
      >
        {canUseInference && (
          <Card data-testid="models-catalog">
            <CardHeader>
              <div>
                <CardTitle>Model catalog ({filteredModels.length})</CardTitle>
                <CardDescription>
                  Compare capabilities, context windows, cost tiers, and per-1M-token pricing.
                </CardDescription>
              </div>
              <div className="w-full sm:w-64">
                <Input
                  data-testid="models-search"
                  aria-label="Search models"
                  placeholder="Filter by model or alias…"
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                />
              </div>
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Provider filter">
                {PROVIDER_FILTERS.map((pf) => (
                  <Button
                    key={pf.id}
                    size="sm"
                    variant={providerFilter === pf.id ? 'primary' : 'outline'}
                    data-testid={`models-filter-${pf.id}`}
                    onClick={() => setProviderFilter(pf.id)}
                  >
                    {pf.label}
                  </Button>
                ))}
              </div>

              {filteredModels.length === 0 ? (
                <p
                  data-testid="models-filter-empty"
                  className="m-0 py-4 text-sm"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  No models match the current provider filter or search query.
                </p>
              ) : (
                <div className="space-y-2">
                  {filteredModels.map((model) => {
                    const { ref, scopeLabel } = canonicalModelRef(model);
                    const tier = costTierLabel(model.cost_tier);
                    const hasReasoning = Boolean(
                      model.reasoning_effort || model.supports_reasoning_effort,
                    );
                    const capabilities: string[] = [];
                    if (model.vision) capabilities.push('Vision');
                    if (model.tool_calls) capabilities.push('Tools');
                    if (hasReasoning) capabilities.push('Reasoning');
                    if (model.structured_outputs) capabilities.push('Structured Output');

                    return (
                      <div
                        key={model.id}
                        data-testid="model-row"
                        data-provider={model.provider}
                        className="flex flex-wrap items-center justify-between gap-3 border p-3"
                        style={{
                          borderColor: 'var(--hugo-fill-border)',
                          borderRadius: 'var(--hugo-radius-md)',
                        }}
                      >
                        <div className="space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-semibold text-sm">{model.display_name}</span>
                            <span
                              className="font-mono text-xs"
                              style={{ color: 'var(--hugo-ink-muted)' }}
                            >
                              {ref}
                            </span>
                            <StatusPill tone="info" label={scopeLabel} />
                            <span
                              className="border px-2.5 py-0.5 text-xs font-medium"
                              style={{
                                borderColor: 'var(--hugo-fill-border-strong)',
                                borderRadius: 'var(--hugo-radius-sm)',
                                color: 'var(--hugo-ink-secondary)',
                              }}
                            >
                              {providerBadgeLabel(model.provider)}
                            </span>
                            {tier && (
                              <span
                                className="border px-2.5 py-0.5 text-xs"
                                style={{
                                  borderColor: 'var(--hugo-fill-border)',
                                  borderRadius: 'var(--hugo-radius-sm)',
                                  color: 'var(--hugo-ink-secondary)',
                                }}
                              >
                                Tier: {tier}
                              </span>
                            )}
                          </div>

                          <div
                            className="flex flex-wrap items-center gap-2 text-xs"
                            style={{ color: 'var(--hugo-ink-secondary)' }}
                          >
                            <span>{formatContextWindow(model.context_window)}</span>
                            <span>
                              In: {formatRateUsd(model.input_per_mtok_micros, model.input_per_mtok)}{' '}
                              / Out:{' '}
                              {formatRateUsd(model.output_per_mtok_micros, model.output_per_mtok)}{' '}
                              per 1M tok
                            </span>
                            {capabilities.map((cap) => (
                              <span
                                key={cap}
                                className="hugo-pill border px-3 py-1 text-xs"
                                style={{
                                  borderColor: 'var(--hugo-fill-border-strong)',
                                  borderRadius: 'var(--hugo-radius-pill)',
                                }}
                              >
                                {cap}
                              </span>
                            ))}
                          </div>
                        </div>

                        <StatusPill
                          tone={model.enabled === false ? 'idle' : 'ok'}
                          label={model.enabled === false ? 'Disabled' : 'Enabled'}
                        />
                      </div>
                    );
                  })}
                </div>
              )}
            </CardContent>
          </Card>
        )}
      </ScreenState>

      <PermissionGate require={{ obj: 'api_key', act: 'admin' }}>
        <Card data-testid="models-apikeys-panel">
          <CardHeader>
            <div>
              <CardTitle>Tenant API keys</CardTitle>
              <CardDescription>
                Mint scoped keys for programmatic access to HUGO Inference. Plaintext secrets are
                shown once on creation.
              </CardDescription>
            </div>
            <StatusPill tone="info" label={`${apiKeys.length} keys`} />
          </CardHeader>
          <CardContent className="space-y-4">
            <form
              onSubmit={(e) => void handleCreateApiKey(e)}
              className="flex flex-wrap items-center gap-2"
            >
              <div className="min-w-[220px] flex-1">
                <Input
                  data-testid="apikey-name-input"
                  aria-label="New API key label"
                  placeholder="Key label (e.g. CI inference key)"
                  value={apiKeyName}
                  onChange={(e) => setApiKeyName(e.target.value)}
                  disabled={!online || createApiKeyMutation.isPending}
                />
              </div>
              <Button
                type="submit"
                variant="primary"
                data-testid="apikey-create"
                disabled={!online || createApiKeyMutation.isPending}
              >
                {createApiKeyMutation.isPending ? 'Creating…' : 'Create API key'}
              </Button>
            </form>

            {createdSecret && (
              <div
                data-testid="apikey-secret-once"
                role="status"
                className="space-y-2 border p-3"
                style={{
                  borderColor: 'var(--hugo-status-warn)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <StatusPill tone="warn" label="Shown once" />
                    <span className="text-sm font-medium">
                      API key created: {createdSecret.name}
                    </span>
                  </div>
                  <Button
                    variant="ghost"
                    size="sm"
                    data-testid="apikey-secret-dismiss"
                    onClick={() => setCreatedSecret(null)}
                  >
                    Dismiss
                  </Button>
                </div>
                <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Copy this secret now — it will never be shown again.
                </p>
                <code
                  data-testid="apikey-secret-value"
                  className="block break-all border p-2 font-mono text-xs"
                  style={{
                    borderColor: 'var(--hugo-fill-border)',
                    borderRadius: 'var(--hugo-radius-sm)',
                  }}
                >
                  {createdSecret.key}
                </code>
              </div>
            )}

            {apiKeysQuery.isPending ? (
              <p
                data-testid="apikeys-loading"
                role="status"
                className="m-0 text-sm"
                style={{ color: 'var(--hugo-ink-secondary)' }}
              >
                Loading tenant API keys…
              </p>
            ) : apiKeysQuery.isError ? (
              <div
                data-testid="apikeys-error"
                role="alert"
                className="flex flex-wrap items-center justify-between gap-2 border p-3"
                style={{
                  borderColor: 'var(--hugo-status-error)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                <div className="flex items-center gap-2 text-sm">
                  <StatusPill tone="error" label="Load failed" />
                  <span>{apiKeysQuery.error?.message ?? 'Unable to load tenant API keys.'}</span>
                </div>
                <Button
                  variant="outline"
                  size="sm"
                  data-testid="apikeys-retry"
                  onClick={() => void apiKeysQuery.refetch()}
                >
                  Retry
                </Button>
              </div>
            ) : apiKeys.length === 0 ? (
              <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                No tenant API keys created yet.
              </p>
            ) : (
              <div className="space-y-2" data-testid="apikeys-list">
                {apiKeys.map((key) => {
                  const revoked = Boolean(key.revoked_at);
                  return (
                    <div
                      key={key.id}
                      data-testid="apikey-row"
                      data-key-id={key.id}
                      className="flex flex-wrap items-center justify-between gap-2 border p-3"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      <div className="space-y-0.5">
                        <div className="font-medium text-sm">{key.name}</div>
                        <div
                          className="font-mono text-xs"
                          style={{ color: 'var(--hugo-ink-secondary)' }}
                        >
                          Scopes: {key.scopes.join(', ') || 'none'} · Created {key.created_at}
                        </div>
                      </div>
                      <div className="flex items-center gap-2">
                        <StatusPill
                          data-testid="apikey-status-pill"
                          tone={revoked ? 'error' : 'ok'}
                          label={revoked ? 'Revoked' : 'Active'}
                        />
                        {!revoked && (
                          <Button
                            variant="danger"
                            size="sm"
                            data-testid="apikey-revoke"
                            data-key-id={key.id}
                            disabled={!online || revokingKeyId === key.id}
                            onClick={() => void handleRevokeApiKey(key.id)}
                          >
                            {revokingKeyId === key.id ? 'Revoking…' : 'Revoke'}
                          </Button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </CardContent>
        </Card>
      </PermissionGate>

      {canWriteCredentials && (
        <DialogRoot open={engineDialogOpen} onOpenChange={setEngineDialogOpen}>
          <DialogContent
            title="Connect provider engine"
            description="Store an encrypted BYOK provider API key in the tenant credential vault."
            data-testid="engine-add-key-dialog"
          >
            <form onSubmit={(e) => void handleConnectEngineSubmit(e)} className="space-y-4">
              <div className="space-y-1">
                <label htmlFor="engine-provider" className="block text-sm font-medium">
                  Provider
                </label>
                <select
                  id="engine-provider"
                  data-testid="engine-provider-select"
                  value={selectedEngine}
                  onChange={(e) => {
                    const next = e.target.value as EngineProviderId;
                    setSelectedEngine(next);
                    const nextMeta = ENGINE_CATALOG.find((item) => item.id === next);
                    setEngineBaseUrl(nextMeta?.defaultBaseUrl ?? '');
                  }}
                  className="hugo-focus-ring w-full border px-3.5 py-2 text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  {ENGINE_CATALOG.map((engine) => (
                    <option key={engine.id} value={engine.id}>
                      {engine.name} ({engine.badge})
                    </option>
                  ))}
                </select>
              </div>

              <div className="space-y-1">
                <div className="flex items-center gap-1.5">
                  <label htmlFor="engine-api-key" className="block text-sm font-medium">
                    API key ({selectedEngineMeta.keyEnvHint})
                  </label>
                  <SecretInfoPopover
                    info={selectedEngineMeta.secretInfo}
                    triggerTestId={`engine-dialog-secret-info-trigger-${selectedEngineMeta.secretKey}`}
                    popoverTestId={`engine-dialog-secret-info-popover-${selectedEngineMeta.secretKey}`}
                    ariaLabel={`About ${selectedEngineMeta.secretKey} in connect dialog`}
                  />
                </div>
                <Input
                  id="engine-api-key"
                  type="password"
                  autoComplete="new-password"
                  data-testid="engine-key-input"
                  placeholder={`Paste ${selectedEngineMeta.keyEnvHint}`}
                  value={engineApiKey}
                  onChange={(e) => setEngineApiKey(e.target.value)}
                  required
                />
              </div>

              {selectedEngineMeta.supportsBaseUrl && (
                <div className="space-y-1">
                  <label htmlFor="engine-base-url" className="block text-sm font-medium">
                    Base URL (optional)
                  </label>
                  <Input
                    id="engine-base-url"
                    data-testid="engine-base-url-input"
                    placeholder={selectedEngineMeta.defaultBaseUrl ?? 'https://api.x.ai/v1'}
                    value={engineBaseUrl}
                    onChange={(e) => setEngineBaseUrl(e.target.value)}
                  />
                </div>
              )}

              {engineError && (
                <p
                  data-testid="engine-form-error"
                  role="alert"
                  className="m-0 text-sm"
                  style={{ color: 'var(--hugo-status-error)' }}
                >
                  {engineError}
                </p>
              )}

              <div className="flex items-center justify-end gap-2 pt-2">
                <Button
                  variant="ghost"
                  data-testid="engine-cancel-key"
                  onClick={() => {
                    setEngineApiKey('');
                    setEngineDialogOpen(false);
                  }}
                >
                  Cancel
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="engine-save-key"
                  disabled={!online || engineCredentialsUnavailable || connectEngineMutation.isPending}
                >
                  {connectEngineMutation.isPending ? 'Connecting…' : 'Save & connect'}
                </Button>
              </div>
            </form>
          </DialogContent>
        </DialogRoot>
      )}
    </section>
  );
}

export default ModelsRoute;
