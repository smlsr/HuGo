import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { useApiClient } from '../../app/api';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  EntityLabel,
  Input,
  ScreenState,
  SecretInfoPopover,
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';
import {
  KNOWN_PLATFORM_SECRETS,
  KNOWN_SECRET_CATEGORIES,
  canonicalVaultSecretName,
  findKnownPlatformSecret,
  type KnownSecretEntry,
} from './knownSecretsCatalog';

type PlatformSecretMetadata = components['schemas']['PlatformSecretMetadata'];
type PlatformSecretExternalStatus = components['schemas']['PlatformSecretExternalStatus'];

interface PlatformSecretsQueryData {
  readonly items: PlatformSecretMetadata[];
  readonly externalStatuses: PlatformSecretExternalStatus[];
}

const SECRETS_QUERY_KEY = ['platform', 'secrets'] as const;

function extractError(error: unknown, fallback: string): string {
  if (error && typeof error === 'object') {
    const rec = error as Record<string, unknown>;
    if (typeof rec.detail === 'string' && rec.detail.trim()) {
      return rec.detail;
    }
    if (typeof rec.title === 'string' && rec.title.trim()) {
      return rec.title;
    }
  }
  if (error instanceof Error && error.message) {
    return error.message;
  }
  return fallback;
}

function isSecretRevoked(sec: PlatformSecretMetadata | undefined): boolean {
  if (!sec) {
    return false;
  }
  return sec.version === 'revoked' || sec.health === 'revoked';
}

function isSecretPendingRef(sec: PlatformSecretMetadata | undefined): boolean {
  return sec?.health === 'pending_ref';
}

function isSecretActiveKMS(sec: PlatformSecretMetadata | undefined): boolean {
  return sec !== undefined && !isSecretRevoked(sec) && !isSecretPendingRef(sec);
}

function matchStoredSecretForEntry(
  entry: KnownSecretEntry,
  secrets: readonly PlatformSecretMetadata[],
): PlatformSecretMetadata | undefined {
  if (entry.vaultSecretName) {
    const byVaultName = secrets.find((s) => (s.name ?? '') === entry.vaultSecretName);
    if (byVaultName) {
      return byVaultName;
    }
  }
  const exact = secrets.find((s) => (s.name ?? '') === entry.key);
  if (exact) {
    return exact;
  }
  if (!entry.aliases || entry.aliases.length === 0) {
    return undefined;
  }
  return secrets.find((s) => entry.aliases?.includes(s.name ?? ''));
}

export function PlatformSecretsPage() {
  const api = useApiClient();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('platform_secret', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('platform_secret', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('platform_secret', 'admin');

  const [filterText, setFilterText] = useState('');
  const [showCreateForm, setShowCreateForm] = useState(false);
  const [secretName, setSecretName] = useState('');
  const [provider, setProvider] = useState('google_ai_studio');
  const [service, setService] = useState('');
  // Write-only secret value; cleared immediately on submit/close/offline/unmount and never rendered.
  const [secretValueInput, setSecretValueInput] = useState('');

  const [rotatingSecretId, setRotatingSecretId] = useState<string | null>(null);
  const [rotateValueInput, setRotateValueInput] = useState('');
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  // Wipe transient secret inputs on unmount so plaintext never lingers in component state.
  useEffect(() => {
    return () => {
      setSecretValueInput('');
      setRotateValueInput('');
    };
  }, []);

  // Wipe transient secret inputs when forms are hidden, offline, or permissions revoked.
  useEffect(() => {
    if (!showCreateForm || !canWrite || !online) {
      setSecretValueInput('');
      if (!showCreateForm) {
        setService('');
      }
    }
  }, [showCreateForm, canWrite, online]);

  const listQuery = useQuery({
    queryKey: SECRETS_QUERY_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformSecretsQueryData> => {
      const { data, error, response } = await api.GET('/api/v1/platform/secrets');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load platform secrets metadata.'));
      }
      return {
        items: data.items ?? [],
        externalStatuses: data.external_statuses ?? [],
      };
    },
  });

  const createMutation = useMutation({
    mutationFn: async (input: {
      name: string;
      provider: string;
      service?: string;
      secretValue: string;
    }): Promise<PlatformSecretMetadata> => {
      const { data, error, response } = await api.POST('/api/v1/platform/secrets', {
        body: {
          name: input.name,
          plane: 'platform_managed',
          provider: input.provider,
          ...(input.service ? { service: input.service } : {}),
          secret_value: input.secretValue,
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to store platform secret.'));
      }
      return data;
    },
    onSuccess: (created) => {
      setSecretValueInput('');
      setSecretName('');
      setService('');
      setShowCreateForm(false);
      setBanner({
        tone: 'ok',
        text: `Stored platform-managed secret "${created.name ?? created.id}" (${created.fingerprint ?? 'sealed'}, v${created.version ?? '1'}).`,
      });
      void queryClient.invalidateQueries({ queryKey: SECRETS_QUERY_KEY });
    },
    onError: (err) => {
      setSecretValueInput('');
      setBanner({ tone: 'error', text: extractError(err, 'Failed to store platform secret.') });
    },
  });

  const rotateMutation = useMutation({
    mutationFn: async (input: {
      secretId: string;
      secretValue: string;
    }): Promise<PlatformSecretMetadata> => {
      const { data, error, response } = await api.POST('/api/v1/platform/secrets/{secretId}/rotate', {
        params: { path: { secretId: input.secretId } },
        body: { secret_value: input.secretValue },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to rotate platform secret.'));
      }
      return data;
    },
    onSuccess: (rotated) => {
      setRotateValueInput('');
      setRotatingSecretId(null);
      setBanner({
        tone: 'ok',
        text: `Rotated "${rotated.name ?? rotated.id}" to v${rotated.version ?? '?'} (${rotated.fingerprint ?? 'updated'}).`,
      });
      void queryClient.invalidateQueries({ queryKey: SECRETS_QUERY_KEY });
    },
    onError: (err) => {
      setRotateValueInput('');
      setBanner({ tone: 'error', text: extractError(err, 'Failed to rotate platform secret.') });
    },
  });

  const revokeMutation = useMutation({
    mutationFn: async (secretId: string): Promise<PlatformSecretMetadata> => {
      const { data, error, response } = await api.POST('/api/v1/platform/secrets/{secretId}/revoke', {
        params: { path: { secretId } },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Failed to revoke platform secret.'));
      }
      return data;
    },
    onSuccess: (revoked) => {
      setRotateValueInput('');
      setRotatingSecretId(null);
      setBanner({
        tone: 'ok',
        text: `Revoked platform secret "${revoked.name ?? revoked.id}".`,
      });
      void queryClient.invalidateQueries({ queryKey: SECRETS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({ tone: 'error', text: extractError(err, 'Failed to revoke platform secret.') });
    },
  });

  const allSecrets = useMemo(
    () => (canRead ? (listQuery.data?.items ?? []) : []),
    [canRead, listQuery.data],
  );

  const externalStatusByKey = useMemo(() => {
    const map = new Map<string, PlatformSecretExternalStatus>();
    if (!canRead) {
      return map;
    }
    for (const status of listQuery.data?.externalStatuses ?? []) {
      map.set(status.key, status);
    }
    return map;
  }, [canRead, listQuery.data]);

  const { catalogBindings, customSecrets } = useMemo(() => {
    const matchedIds = new Set<string>();
    const bindings = KNOWN_PLATFORM_SECRETS.map((entry) => {
      const stored = matchStoredSecretForEntry(entry, allSecrets);
      if (stored) {
        matchedIds.add(stored.id ?? stored.name ?? entry.key);
      }
      return {
        entry,
        stored,
        external: externalStatusByKey.get(entry.key),
      };
    });
    const custom = allSecrets.filter((s) => !matchedIds.has(s.id ?? s.name ?? ''));
    return { catalogBindings: bindings, customSecrets: custom };
  }, [allSecrets, externalStatusByKey]);

  const normalizedQuery = filterText.trim().toLowerCase();

  const filteredCatalogByCategory = useMemo(() => {
    const matching = catalogBindings.filter(({ entry, stored, external }) => {
      if (!normalizedQuery) {
        return true;
      }
      return (
        entry.key.toLowerCase().includes(normalizedQuery) ||
        (entry.vaultSecretName ?? '').toLowerCase().includes(normalizedQuery) ||
        entry.category.toLowerCase().includes(normalizedQuery) ||
        entry.provider.toLowerCase().includes(normalizedQuery) ||
        entry.service.toLowerCase().includes(normalizedQuery) ||
        entry.summary.toLowerCase().includes(normalizedQuery) ||
        entry.consumers.some((c) => c.toLowerCase().includes(normalizedQuery)) ||
        (stored?.name ?? '').toLowerCase().includes(normalizedQuery) ||
        (stored?.provider ?? '').toLowerCase().includes(normalizedQuery) ||
        (stored?.plane ?? '').toLowerCase().includes(normalizedQuery) ||
        (external?.source ?? '').toLowerCase().includes(normalizedQuery) ||
        (external?.secret_ref ?? '').toLowerCase().includes(normalizedQuery)
      );
    });

    return KNOWN_SECRET_CATEGORIES.map((category) => ({
      category,
      rows: matching.filter((item) => item.entry.category === category),
    })).filter((group) => group.rows.length > 0);
  }, [catalogBindings, normalizedQuery]);

  const filteredCustomSecrets = useMemo(() => {
    if (!normalizedQuery) {
      return customSecrets;
    }
    return customSecrets.filter(
      (s) =>
        (s.name ?? '').toLowerCase().includes(normalizedQuery) ||
        (s.provider ?? '').toLowerCase().includes(normalizedQuery) ||
        (s.service ?? '').toLowerCase().includes(normalizedQuery) ||
        (s.plane ?? '').toLowerCase().includes(normalizedQuery),
    );
  }, [customSecrets, normalizedQuery]);

  const visibleStoredSecrets = useMemo(() => {
    const out: PlatformSecretMetadata[] = [];
    for (const group of filteredCatalogByCategory) {
      for (const row of group.rows) {
        if (row.stored) {
          out.push(row.stored);
        }
      }
    }
    for (const sec of filteredCustomSecrets) {
      out.push(sec);
    }
    return out;
  }, [filteredCatalogByCategory, filteredCustomSecrets]);

  // Clear rotation secret input whenever the targeted secret is closed, filtered out, revoked, or offline.
  useEffect(() => {
    if (!rotatingSecretId || !canWrite || !online) {
      setRotateValueInput('');
      if (!canWrite || !online) {
        setRotatingSecretId(null);
      }
      return;
    }
    const visible = visibleStoredSecrets.find(
      (s) => (s.id ?? s.name ?? 'secret') === rotatingSecretId,
    );
    if (!visible || isSecretRevoked(visible)) {
      setRotateValueInput('');
      setRotatingSecretId(null);
    }
  }, [rotatingSecretId, visibleStoredSecrets, canWrite, online]);

  const matchedFormKnownSecret = useMemo(
    () => findKnownPlatformSecret(secretName),
    [secretName],
  );

  const openSetKnownSecretForm = (entry: KnownSecretEntry) => {
    setRotateValueInput('');
    setRotatingSecretId(null);
    setSecretValueInput('');
    setSecretName(canonicalVaultSecretName(entry));
    setProvider(entry.provider);
    setService(entry.service);
    setShowCreateForm(true);
  };

  const handleSelectCatalogPreset = (selectedKey: string) => {
    setSecretValueInput('');
    if (!selectedKey) {
      setSecretName('');
      setService('');
      return;
    }
    const entry = KNOWN_PLATFORM_SECRETS.find((item) => item.key === selectedKey);
    if (!entry) {
      setService('');
      return;
    }
    setSecretName(canonicalVaultSecretName(entry));
    setProvider(entry.provider);
    setService(entry.service);
  };

  const outerLifecycle: ScreenLifecycleState = useMemo(() => {
    if (!permissionsLoaded) {
      return 'loading';
    }
    if (!canRead) {
      return 'error';
    }
    if (!online) {
      return 'offline';
    }
    if (listQuery.isLoading) {
      return 'loading';
    }
    if (listQuery.isError) {
      return 'error';
    }
    if (
      normalizedQuery !== '' &&
      filteredCatalogByCategory.length === 0 &&
      filteredCustomSecrets.length === 0 &&
      !showCreateForm
    ) {
      return 'empty';
    }
    return 'ready';
  }, [
    permissionsLoaded,
    canRead,
    online,
    listQuery.isLoading,
    listQuery.isError,
    normalizedQuery,
    filteredCatalogByCategory.length,
    filteredCustomSecrets.length,
    showCreateForm,
  ]);

  const totalKnownConfigured = useMemo(
    () =>
      catalogBindings.filter(
        ({ stored, external }) => isSecretActiveKMS(stored) || Boolean(external?.configured),
      ).length,
    [catalogBindings],
  );

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-platform-secrets" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-platform-secrets" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="Forbidden: platform_secret:read capability is required."
          />
        </div>
      </section>
    );
  }

  const renderInlineRotateForm = (secId: string) => (
    <form
      data-testid="platform-secret-rotate-form"
      className="flex flex-wrap items-end gap-2 border-t pt-3"
      style={{ borderColor: 'var(--hugo-fill-border)' }}
      onSubmit={(event) => {
        event.preventDefault();
        if (!rotateValueInput) {
          return;
        }
        const payload = rotateValueInput;
        setRotateValueInput('');
        rotateMutation.mutate({ secretId: secId, secretValue: payload });
      }}
    >
      <label className="flex min-w-[240px] flex-1 flex-col gap-1 text-sm">
        <span className="font-medium">Replacement platform secret (write-only)</span>
        <Input
          type="password"
          autoComplete="new-password"
          data-testid="platform-secret-rotate-input"
          value={rotateValueInput}
          onChange={(event) => setRotateValueInput(event.target.value)}
        />
      </label>
      <Button
        type="submit"
        size="sm"
        variant="primary"
        data-testid="platform-secret-rotate-submit"
        disabled={rotateMutation.isPending}
      >
        Apply rotation
      </Button>
    </form>
  );

  return (
    <section data-testid="screen-platform-secrets" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">KMS Platform Secrets</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage all platform-owned HuGo secrets with built-in catalog guidance. Strictly
            metadata-only and isolated from tenant BYOK vaults.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Input
            aria-label="Filter platform secrets"
            data-testid="platform-secret-filter"
            placeholder="Filter by key, category, service, or provider"
            disabled={!online}
            value={filterText}
            onChange={(event) => setFilterText(event.target.value)}
          />
          <PermissionGate require={{ obj: 'platform_secret', act: 'write' }}>
            <Button
              variant="primary"
              data-testid="platform-secret-create"
              disabled={!online}
              onClick={() => {
                setSecretValueInput('');
                setService('');
                setSecretName('');
                setShowCreateForm((prev) => !prev);
              }}
            >
              {showCreateForm ? 'Close form' : 'Create platform secret'}
            </Button>
          </PermissionGate>
        </div>
      </header>

      {banner && (
        <div
          role={banner.tone === 'error' ? 'alert' : 'status'}
          data-testid="platform-secret-banner"
          className="flex items-center gap-2 border px-3 py-2 text-sm"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            backgroundColor: 'var(--hugo-surface-panel)',
            borderRadius: 'var(--hugo-radius-sm)',
          }}
        >
          <StatusPill tone={banner.tone} label={banner.tone === 'ok' ? 'Updated' : 'Error'} />
          <span>{banner.text}</span>
        </div>
      )}

      {showCreateForm && canWrite && online && (
        <Card data-testid="platform-secret-create-form">
          <CardHeader>
            <CardTitle>Write-Only Platform Secret</CardTitle>
            <CardDescription>
              Plane: `platform_managed` (never tenant BYOK). Plaintext is masked and discarded
              immediately on submit.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              className="grid gap-3 md:grid-cols-2"
              onSubmit={(event) => {
                event.preventDefault();
                const trimmedName = secretName.trim();
                if (!trimmedName || !secretValueInput) {
                  return;
                }
                const matched = findKnownPlatformSecret(trimmedName);
                const submittedName = matched ? canonicalVaultSecretName(matched) : trimmedName;
                const submittedService = matched ? matched.service : service.trim() || undefined;
                const payload = secretValueInput;
                setSecretValueInput('');
                createMutation.mutate({
                  name: submittedName,
                  provider: provider.trim(),
                  service: submittedService,
                  secretValue: payload,
                });
              }}
            >
              <label className="flex flex-col gap-1 text-sm md:col-span-2">
                <span className="font-medium">Known secret preset (optional)</span>
                <select
                  aria-label="Known secret preset"
                  data-testid="platform-secret-catalog-select"
                  value={matchedFormKnownSecret?.key ?? ''}
                  onChange={(event) => handleSelectCatalogPreset(event.target.value)}
                  className="hugo-focus-ring w-full border px-2.5 py-2 text-sm"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    backgroundColor: 'var(--hugo-fill-subtle)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <option value="">Custom secret name...</option>
                  {KNOWN_SECRET_CATEGORIES.map((category) => (
                    <optgroup key={category} label={category}>
                      {KNOWN_PLATFORM_SECRETS.filter((item) => item.category === category).map(
                        (item) => (
                          <option key={item.key} value={item.key}>
                            {item.key} ({item.provider})
                          </option>
                        ),
                      )}
                    </optgroup>
                  ))}
                </select>
              </label>

              <div className="flex flex-col gap-1 text-sm">
                <div className="flex items-center gap-1.5">
                  <label htmlFor="platform-secret-name-field" className="font-medium">
                    Secret name
                  </label>
                  {matchedFormKnownSecret && (
                    <SecretInfoPopover
                      info={matchedFormKnownSecret}
                      triggerTestId={`secret-form-info-trigger-${matchedFormKnownSecret.key}`}
                      popoverTestId={`secret-form-info-popover-${matchedFormKnownSecret.key}`}
                      ariaLabel={`About ${matchedFormKnownSecret.key} in create form`}
                    />
                  )}
                </div>
                <Input
                  id="platform-secret-name-field"
                  data-testid="platform-secret-name-input"
                  placeholder="GEMINI_API_KEY"
                  value={secretName}
                  onChange={(event) => {
                    const next = event.target.value;
                    setSecretName(next);
                    const matched = findKnownPlatformSecret(next);
                    if (matched) {
                      setProvider(matched.provider);
                      setService(matched.service);
                    } else {
                      setService('');
                    }
                  }}
                />
              </div>
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Service / provider</span>
                <Input
                  data-testid="platform-secret-provider-input"
                  placeholder="google_ai_studio"
                  value={provider}
                  onChange={(event) => setProvider(event.target.value)}
                />
              </label>
              <label className="flex flex-col gap-1 text-sm md:col-span-2">
                <span className="font-medium">Secret value (write-only, masked)</span>
                <Input
                  type="password"
                  autoComplete="new-password"
                  data-testid="platform-secret-value-input"
                  value={secretValueInput}
                  onChange={(event) => setSecretValueInput(event.target.value)}
                />
              </label>
              <div className="flex items-center gap-2 md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="platform-secret-submit"
                  disabled={createMutation.isPending}
                >
                  Save platform secret
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => {
                    setSecretValueInput('');
                    setSecretName('');
                    setService('');
                    setShowCreateForm(false);
                  }}
                >
                  Cancel
                </Button>
              </div>
            </form>
          </CardContent>
        </Card>
      )}

      <ScreenState
        state={outerLifecycle}
        emptyTitle="No platform secrets match this filter"
        emptyDescription="Clear the filter or create a custom platform-managed secret."
        errorMessage={extractError(listQuery.error, 'Unable to load platform secrets.')}
        onRetry={() => void listQuery.refetch()}
        retryTestId="platform-secrets-retry"
      >
        <div className="space-y-5" data-testid="platform-secret-list">
          {allSecrets.length === 0 && normalizedQuery === '' && !showCreateForm && (
            <ScreenState
              state="empty"
              emptyTitle="No KMS platform secrets stored yet"
              emptyDescription="Use Set on any known platform secret below or create a custom secret."
            />
          )}

          {filteredCatalogByCategory.length > 0 && (
            <div className="space-y-4" data-testid="platform-secrets-catalog">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h2 className="m-0 text-base font-semibold">Known Platform Secrets Catalog</h2>
                  <p className="m-0 mt-0.5 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Select the info icon next to any secret to see what it powers, consuming
                    services, cloud requirement, and rotation instructions.
                  </p>
                </div>
                <StatusPill
                  tone={totalKnownConfigured > 0 ? 'ok' : 'idle'}
                  label={`${totalKnownConfigured} / ${KNOWN_PLATFORM_SECRETS.length} configured`}
                />
              </div>

              {filteredCatalogByCategory.map(({ category, rows }) => (
                <section
                  key={category}
                  data-testid={`platform-secret-category-${category.toLowerCase().replace(/[^a-z0-9]+/g, '-')}`}
                  className="space-y-2.5"
                >
                  <h3
                    className="m-0 text-xs font-semibold uppercase tracking-wide"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    {category}
                  </h3>
                  <div className="space-y-2.5">
                    {rows.map(({ entry, stored, external }) => {
                      const secId = stored ? (stored.id ?? stored.name ?? entry.key) : null;
                      const revoked = isSecretRevoked(stored);
                      const pendingRef = isSecretPendingRef(stored);
                      const hasActiveKMS = isSecretActiveKMS(stored);
                      const hasExternal = Boolean(external?.configured);

                      let statusTone: StatusTone = 'idle';
                      let statusLabel = 'Not set';
                      if (hasActiveKMS) {
                        statusTone = 'ok';
                        statusLabel = 'Configured';
                      } else if (revoked) {
                        statusTone = 'error';
                        statusLabel = 'Revoked';
                      } else if (hasExternal && external?.source === 'gsm') {
                        statusTone = 'info';
                        statusLabel = 'External / GSM';
                      } else if (hasExternal && external?.source === 'env') {
                        statusTone = 'info';
                        statusLabel = 'External / Env';
                      } else if (pendingRef) {
                        statusTone = 'warn';
                        statusLabel = 'Pending';
                      }

                      return (
                        <Card
                          key={entry.key}
                          data-testid={
                            secId
                              ? `platform-secret-row-${secId}`
                              : `platform-secret-catalog-row-${entry.key}`
                          }
                        >
                          <CardHeader className="flex flex-wrap flex-row items-start justify-between gap-2">
                            <div className="min-w-0 flex-1 space-y-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <CardTitle className="font-mono text-sm">{entry.key}</CardTitle>
                                <SecretInfoPopover info={entry} />
                                {entry.vaultSecretName && (
                                  <span
                                    className="border px-2.5 py-0.5 font-mono text-[11px]"
                                    style={{
                                      borderColor: 'var(--hugo-fill-border)',
                                      backgroundColor: 'var(--hugo-fill-subtle)',
                                      borderRadius: 'var(--hugo-radius-sm)',
                                      color: 'var(--hugo-ink-secondary)',
                                    }}
                                  >
                                    {entry.vaultSecretName}
                                  </span>
                                )}
                              </div>
                              <CardDescription>{entry.summary}</CardDescription>
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              {stored && (
                                <StatusPill
                                  tone="info"
                                  label={stored.plane ?? 'platform_managed'}
                                />
                              )}
                              <StatusPill
                                data-testid={`platform-secret-status-${entry.key}`}
                                tone={statusTone}
                                label={statusLabel}
                              />
                            </div>
                          </CardHeader>

                          <CardContent className="space-y-3">
                            {stored ? (
                              <div
                                className="space-y-1 text-xs"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                <div>
                                  Provider: {stored.provider ?? entry.provider} · Fingerprint:{' '}
                                  <span className="font-mono">{stored.fingerprint ?? 'masked'}</span>{' '}
                                  · Version: {stored.version ?? '1'} · Rotated at:{' '}
                                  {stored.rotated_at ?? 'not rotated yet'}
                                </div>
                                {hasActiveKMS && hasExternal && external?.secret_ref && (
                                  <div>
                                    External fallback detected ({external.secret_ref}); active KMS
                                    vault value overrides at runtime.
                                  </div>
                                )}
                                {pendingRef && !hasExternal && (
                                  <div>
                                    Pending KMS secret value (metadata placeholder only; set a value
                                    to activate).
                                  </div>
                                )}
                                {pendingRef && hasExternal && external?.secret_ref && (
                                  <div>
                                    KMS row is pending a sealed value; external source (
                                    <span className="font-mono">{external.secret_ref}</span>) is
                                    active.
                                  </div>
                                )}
                              </div>
                            ) : hasExternal ? (
                              <div
                                className="text-xs"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                Source:{' '}
                                <span className="font-mono">
                                  {external?.secret_ref ?? external?.source}
                                </span>{' '}
                                (metadata-only external probe; plaintext is never displayed)
                              </div>
                            ) : (
                              <div
                                className="text-xs"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                Provider: {entry.provider} · Consumed by:{' '}
                                {entry.consumers.join(', ')}
                              </div>
                            )}

                            <div className="flex flex-wrap items-center gap-2">
                              {hasActiveKMS && secId ? (
                                <>
                                  <PermissionGate
                                    require={{ obj: 'platform_secret', act: 'write' }}
                                  >
                                    <Button
                                      size="sm"
                                      variant="outline"
                                      data-testid="platform-secret-rotate"
                                      disabled={!online}
                                      onClick={() => {
                                        setRotateValueInput('');
                                        setRotatingSecretId(
                                          rotatingSecretId === secId ? null : secId,
                                        );
                                      }}
                                    >
                                      Rotate
                                    </Button>
                                  </PermissionGate>
                                  <PermissionGate
                                    require={{ obj: 'platform_secret', act: 'admin' }}
                                  >
                                    <Button
                                      size="sm"
                                      variant="danger"
                                      data-testid="platform-secret-revoke"
                                      disabled={!online || !canAdmin || revokeMutation.isPending}
                                      onClick={() => revokeMutation.mutate(secId)}
                                    >
                                      Revoke
                                    </Button>
                                  </PermissionGate>
                                </>
                              ) : (
                                <PermissionGate require={{ obj: 'platform_secret', act: 'write' }}>
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    data-testid={`platform-secret-set-${entry.key}`}
                                    disabled={!online}
                                    onClick={() => openSetKnownSecretForm(entry)}
                                  >
                                    {hasExternal ? 'Override in KMS' : 'Set'}
                                  </Button>
                                </PermissionGate>
                              )}
                            </div>

                            {secId &&
                              rotatingSecretId === secId &&
                              canWrite &&
                              online &&
                              !revoked &&
                              renderInlineRotateForm(secId)}
                          </CardContent>
                        </Card>
                      );
                    })}
                  </div>
                </section>
              ))}
            </div>
          )}

          {filteredCustomSecrets.length > 0 && (
            <div className="space-y-3" data-testid="platform-custom-secrets">
              <div>
                <h2 className="m-0 text-base font-semibold">Custom Platform Secrets</h2>
                <p className="m-0 mt-0.5 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Additional KMS-sealed platform secrets not listed in the built-in catalog.
                </p>
              </div>
              {filteredCustomSecrets.map((sec) => {
                const secId = sec.id ?? sec.name ?? 'secret';
                const revoked = isSecretRevoked(sec);
                const pendingRef = isSecretPendingRef(sec);
                return (
                  <Card key={secId} data-testid={`platform-secret-row-${secId}`}>
                    <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                      <div>
                        <CardTitle>
                          <EntityLabel
                            id={secId}
                            displayName={sec.name}
                            fallbackLabel="Platform Secret"
                          />
                        </CardTitle>
                        <CardDescription>
                          Provider: {sec.provider ?? 'platform'} · Fingerprint:{' '}
                          <span className="font-mono">{sec.fingerprint ?? 'masked'}</span> ·
                          Version: {sec.version ?? '1'}
                        </CardDescription>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <StatusPill tone="info" label={sec.plane ?? 'platform_managed'} />
                        <StatusPill
                          tone={revoked ? 'error' : pendingRef ? 'warn' : 'ok'}
                          label={revoked ? 'Revoked' : pendingRef ? 'Pending' : (sec.health ?? 'Active')}
                        />
                      </div>
                    </CardHeader>
                    <CardContent className="space-y-3">
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Rotated at: {sec.rotated_at ?? 'not rotated yet'} · Value: Masked
                        (write-only KMS reference)
                      </div>

                      {!revoked && (
                        <div className="flex flex-wrap items-center gap-2">
                          <PermissionGate require={{ obj: 'platform_secret', act: 'write' }}>
                            <Button
                              size="sm"
                              variant="outline"
                              data-testid="platform-secret-rotate"
                              disabled={!online}
                              onClick={() => {
                                setRotateValueInput('');
                                setRotatingSecretId(rotatingSecretId === secId ? null : secId);
                              }}
                            >
                              Rotate
                            </Button>
                          </PermissionGate>
                          <PermissionGate require={{ obj: 'platform_secret', act: 'admin' }}>
                            <Button
                              size="sm"
                              variant="danger"
                              data-testid="platform-secret-revoke"
                              disabled={!online || !canAdmin || revokeMutation.isPending}
                              onClick={() => revokeMutation.mutate(secId)}
                            >
                              Revoke
                            </Button>
                          </PermissionGate>
                        </div>
                      )}

                      {rotatingSecretId === secId &&
                        canWrite &&
                        online &&
                        !revoked &&
                        renderInlineRotateForm(secId)}
                    </CardContent>
                  </Card>
                );
              })}
            </div>
          )}
        </div>
      </ScreenState>
    </section>
  );
}
