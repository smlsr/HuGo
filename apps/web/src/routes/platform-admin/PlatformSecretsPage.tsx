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
  StatusPill,
  type ScreenLifecycleState,
  type StatusTone,
} from '../../components/ui';

type PlatformSecretMetadata = components['schemas']['PlatformSecretMetadata'];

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
    }
  }, [showCreateForm, canWrite, online]);

  const listQuery = useQuery({
    queryKey: SECRETS_QUERY_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<PlatformSecretMetadata[]> => {
      const { data, error, response } = await api.GET('/api/v1/platform/secrets');
      if (error || !response.ok || !data) {
        throw new Error(extractError(error, 'Unable to load platform secrets metadata.'));
      }
      return data.items ?? [];
    },
  });

  const createMutation = useMutation({
    mutationFn: async (input: {
      name: string;
      provider: string;
      secretValue: string;
    }): Promise<PlatformSecretMetadata> => {
      const { data, error, response } = await api.POST('/api/v1/platform/secrets', {
        body: {
          name: input.name,
          plane: 'platform_managed',
          provider: input.provider,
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

  const allSecrets = useMemo(() => (canRead ? (listQuery.data ?? []) : []), [canRead, listQuery.data]);
  const filteredSecrets = useMemo(() => {
    const q = filterText.trim().toLowerCase();
    if (!q) {
      return allSecrets;
    }
    return allSecrets.filter(
      (s) =>
        (s.name ?? '').toLowerCase().includes(q) ||
        (s.provider ?? '').toLowerCase().includes(q) ||
        (s.plane ?? '').toLowerCase().includes(q),
    );
  }, [allSecrets, filterText]);

  // Clear rotation secret input whenever the targeted secret is closed, filtered out, revoked, or offline.
  useEffect(() => {
    if (!rotatingSecretId || !canWrite || !online) {
      setRotateValueInput('');
      if (!canWrite || !online) {
        setRotatingSecretId(null);
      }
      return;
    }
    const visible = filteredSecrets.find(
      (s) => (s.id ?? s.name ?? 'secret') === rotatingSecretId,
    );
    const isRevoked = visible?.version === 'revoked' || visible?.health === 'revoked';
    if (!visible || isRevoked) {
      setRotateValueInput('');
      setRotatingSecretId(null);
    }
  }, [rotatingSecretId, filteredSecrets, canWrite, online]);

  const lifecycle: ScreenLifecycleState = useMemo(() => {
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
    if (filteredSecrets.length === 0 && !showCreateForm) {
      return 'empty';
    }
    return 'ready';
  }, [
    permissionsLoaded,
    canRead,
    online,
    listQuery.isLoading,
    listQuery.isError,
    filteredSecrets.length,
    showCreateForm,
  ]);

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

  return (
    <section data-testid="screen-platform-secrets" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">KMS Platform Secrets</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Platform-managed secrets for Bifrost, OTel, and maintenance automation. Strictly
            metadata-only and separate from tenant BYOK vaults.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Input
            aria-label="Filter platform secrets"
            data-testid="platform-secret-filter"
            placeholder="Filter by service or provider"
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
                if (!secretName.trim() || !secretValueInput) {
                  return;
                }
                const payload = secretValueInput;
                setSecretValueInput('');
                createMutation.mutate({
                  name: secretName.trim(),
                  provider: provider.trim(),
                  secretValue: payload,
                });
              }}
            >
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Secret name</span>
                <Input
                  data-testid="platform-secret-name-input"
                  placeholder="GEMINI_API_KEY"
                  value={secretName}
                  onChange={(event) => setSecretName(event.target.value)}
                />
              </label>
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
        state={lifecycle}
        emptyTitle="No platform secrets match this filter"
        emptyDescription="Platform-managed KMS secret metadata will appear here."
        errorMessage={extractError(listQuery.error, 'Unable to load platform secrets.')}
        onRetry={() => void listQuery.refetch()}
        retryTestId="platform-secrets-retry"
      >
        <div className="space-y-3" data-testid="platform-secret-list">
          {filteredSecrets.map((sec) => {
            const secId = sec.id ?? sec.name ?? 'secret';
            const isRevoked = sec.version === 'revoked' || sec.health === 'revoked';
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
                      <span className="font-mono">{sec.fingerprint ?? 'masked'}</span> · Version:{' '}
                      {sec.version ?? '1'}
                    </CardDescription>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <StatusPill tone="info" label={sec.plane ?? 'platform_managed'} />
                    <StatusPill
                      tone={isRevoked ? 'error' : 'ok'}
                      label={isRevoked ? 'Revoked' : (sec.health ?? 'Active')}
                    />
                  </div>
                </CardHeader>
                <CardContent className="space-y-3">
                  <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Rotated at: {sec.rotated_at ?? '—'} · Value: Masked (write-only KMS reference)
                  </div>

                  {!isRevoked && (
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

                  {rotatingSecretId === secId && canWrite && online && !isRevoked && (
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
                        <span className="font-medium">
                          Replacement platform secret (write-only)
                        </span>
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
                  )}
                </CardContent>
              </Card>
            );
          })}
        </div>
      </ScreenState>
    </section>
  );
}
