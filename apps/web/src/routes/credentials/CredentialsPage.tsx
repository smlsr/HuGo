import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { components } from '@hugo/api-client-ts';
import { createIdempotencyKey, useApiClient } from '../../app/api';
import { PermissionGate, useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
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
  type StatusTone,
} from '../../components/ui';

type Credential = components['schemas']['Credential'];
type CredentialKind = components['schemas']['CredentialKind'];
type CredentialList = components['schemas']['CredentialList'];
type CredentialScope = components['schemas']['CredentialScope'];

const CREDENTIALS_QUERY_KEY = ['credentials', 'list'] as const;

const CREDENTIAL_KINDS: readonly CredentialKind[] = [
  'login',
  'password',
  'api_token',
  'totp_seed',
  'header_bundle',
] as const;

function credentialKindLabel(kind: CredentialKind): string {
  switch (kind) {
    case 'login':
      return 'Site login';
    case 'password':
      return 'Password';
    case 'api_token':
      return 'API token';
    case 'totp_seed':
      return 'TOTP seed';
    case 'header_bundle':
      return 'Header bundle';
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

function credentialScopeLabel(scope: CredentialScope): string {
  switch (scope) {
    case 'user':
      return 'Personal';
    case 'bot':
      return 'Bot-scoped';
    case 'account':
      return 'Org-wide';
    default: {
      const _exhaustive: never = scope;
      return _exhaustive;
    }
  }
}

function parseCsvList(raw: string): string[] {
  return raw
    .split(',')
    .map((entry) => entry.trim())
    .filter((entry) => entry.length > 0);
}

function secretPlaceholderForKind(kind: CredentialKind): string {
  switch (kind) {
    case 'login':
      return 'Enter account password';
    case 'password':
      return 'Enter password';
    case 'api_token':
      return 'Enter API token';
    case 'totp_seed':
      return 'Enter Base32 TOTP seed or otpauth:// URI';
    case 'header_bundle':
      return 'JSON object {"Authorization":"Bearer ..."} or Header: value';
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

/**
 * Builds the canonical write-only vault payload map matching backend consumers
 * (`SecretTyper`, `extractTOTPFromVaultPayload`, and skill sandbox injection).
 */
export function buildCredentialPayload(
  kind: CredentialKind,
  secretValue: string,
  usernameHint?: string,
): Record<string, string> {
  switch (kind) {
    case 'login': {
      const payload: Record<string, string> = { password: secretValue };
      const trimmedUser = usernameHint?.trim();
      if (trimmedUser) {
        payload.username = trimmedUser;
      }
      return payload;
    }
    case 'password':
      return { password: secretValue };
    case 'api_token':
      return { token: secretValue };
    case 'totp_seed':
      return { totp_seed: secretValue.trim() };
    case 'header_bundle': {
      const trimmed = secretValue.trim();
      if (!trimmed) {
        throw new Error('Header bundle cannot be empty.');
      }
      if (trimmed.startsWith('{')) {
        let parsed: unknown;
        try {
          parsed = JSON.parse(trimmed);
        } catch {
          throw new Error('Header bundle JSON must be a valid JSON object of string header values.');
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error('Header bundle JSON must be an object mapping header names to strings.');
        }
        const headers: Record<string, string> = {};
        for (const [key, val] of Object.entries(parsed as Record<string, unknown>)) {
          const k = key.trim();
          if (!k || typeof val !== 'string' || !val.trim()) {
            throw new Error('Every header_bundle entry must have a non-empty name and string value.');
          }
          headers[k] = val.trim();
        }
        if (Object.keys(headers).length === 0) {
          throw new Error('Header bundle must contain at least one header.');
        }
        return headers;
      }
      if (trimmed.includes(':')) {
        const headers: Record<string, string> = {};
        for (const line of trimmed.split(/\r?\n/)) {
          const cleanLine = line.trim();
          if (!cleanLine) {
            continue;
          }
          const colonIdx = cleanLine.indexOf(':');
          if (colonIdx <= 0) {
            throw new Error('Header lines must use "Header-Name: value" format.');
          }
          const key = cleanLine.slice(0, colonIdx).trim();
          const val = cleanLine.slice(colonIdx + 1).trim();
          if (!key || !val) {
            throw new Error('Header lines must have non-empty name and value.');
          }
          headers[key] = val;
        }
        if (Object.keys(headers).length === 0) {
          throw new Error('Header bundle must contain at least one header.');
        }
        return headers;
      }
      return { Authorization: trimmed };
    }
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

function extractErrorMessage(error: unknown, fallback: string): string {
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

export function CredentialsPage() {
  const api = useApiClient();
  const auth = useAuth();
  const perms = usePermissions();
  const online = useOnlineStatus();
  const queryClient = useQueryClient();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('credential', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('credential', 'write');
  const canAdmin = permissionsLoaded && perms.hasPermission('credential', 'admin');
  const currentUserId = auth.user?.id;

  const [showCreateForm, setShowCreateForm] = useState(false);
  const [name, setName] = useState('');
  const [kind, setKind] = useState<CredentialKind>('login');
  const [scope, setScope] = useState<CredentialScope>('user');
  const [sitePatternsInput, setSitePatternsInput] = useState('');
  const [usernameHint, setUsernameHint] = useState('');
  const [allowedBotsInput, setAllowedBotsInput] = useState('');
  // Write-only masked secret input; wiped immediately on submit/close/unmount.
  const [secretInput, setSecretInput] = useState('');

  const [rotatingId, setRotatingId] = useState<string | null>(null);
  const [rotateSecretInput, setRotateSecretInput] = useState('');

  const [grantsEditId, setGrantsEditId] = useState<string | null>(null);
  const [grantsInput, setGrantsInput] = useState('');

  const [confirmRevokeId, setConfirmRevokeId] = useState<string | null>(null);
  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  useEffect(() => {
    return () => {
      setSecretInput('');
      setRotateSecretInput('');
    };
  }, []);

  useEffect(() => {
    if (!showCreateForm || !canWrite || !online) {
      setSecretInput('');
    }
  }, [showCreateForm, canWrite, online]);

  useEffect(() => {
    if (!rotatingId || !canWrite || !online) {
      setRotateSecretInput('');
    }
  }, [rotatingId, canWrite, online]);

  const listQuery = useQuery({
    queryKey: CREDENTIALS_QUERY_KEY,
    enabled: canRead && online,
    queryFn: async (): Promise<CredentialList> => {
      const { data, error, response } = await api.GET('/api/v1/credentials', {
        params: { query: { include_revoked: true } },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractErrorMessage(error, 'Unable to load credentials vault.'));
      }
      return data;
    },
  });

  const createMutation = useMutation({
    mutationFn: async (input: {
      name: string;
      kind: CredentialKind;
      scope: CredentialScope;
      sitePatterns: string[];
      usernameHint: string;
      allowedBotIds: string[];
      payload: Record<string, string>;
    }): Promise<Credential> => {
      const { data, error, response } = await api.POST('/api/v1/credentials', {
        params: {
          header: { 'Idempotency-Key': createIdempotencyKey('credential-create') },
        },
        body: {
          name: input.name,
          kind: input.kind,
          scope: input.scope,
          site_patterns: input.sitePatterns,
          username_hint: input.usernameHint || undefined,
          allowed_bot_ids: input.allowedBotIds,
          payload: input.payload,
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractErrorMessage(error, 'Failed to seal credential.'));
      }
      return data;
    },
    onSuccess: (created) => {
      setSecretInput('');
      setName('');
      setSitePatternsInput('');
      setUsernameHint('');
      setAllowedBotsInput('');
      setShowCreateForm(false);
      setBanner({
        tone: 'ok',
        text: `Sealed credential "${created.name}" (${created.key_version}). Plaintext discarded from browser memory.`,
      });
      void queryClient.invalidateQueries({ queryKey: CREDENTIALS_QUERY_KEY });
    },
    onError: (err) => {
      setSecretInput('');
      setBanner({
        tone: 'error',
        text: extractErrorMessage(err, 'Failed to seal credential.'),
      });
    },
  });

  const rotateMutation = useMutation({
    mutationFn: async (input: {
      credential: Credential;
      payload: Record<string, string>;
    }): Promise<Credential> => {
      const { data, error, response } = await api.POST('/api/v1/credentials/{credentialId}/rotate', {
        params: {
          path: { credentialId: input.credential.id },
          header: { 'Idempotency-Key': createIdempotencyKey('credential-rotate') },
        },
        body: {
          expected_version: input.credential.version,
          payload: input.payload,
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractErrorMessage(error, 'Failed to rotate credential.'));
      }
      return data;
    },
    onSuccess: (rotated) => {
      setRotateSecretInput('');
      setRotatingId(null);
      setBanner({
        tone: 'ok',
        text: `Rotated "${rotated.name}" to version ${rotated.version}.`,
      });
      void queryClient.invalidateQueries({ queryKey: CREDENTIALS_QUERY_KEY });
    },
    onError: (err) => {
      setRotateSecretInput('');
      setBanner({
        tone: 'error',
        text: extractErrorMessage(err, 'Failed to rotate credential.'),
      });
    },
  });

  const grantsMutation = useMutation({
    mutationFn: async (input: {
      credentialId: string;
      allowedBotIds: string[];
    }): Promise<Credential> => {
      const { data, error, response } = await api.PUT('/api/v1/credentials/{credentialId}/grants', {
        params: {
          path: { credentialId: input.credentialId },
          header: { 'Idempotency-Key': createIdempotencyKey('credential-grants') },
        },
        body: {
          allowed_bot_ids: input.allowedBotIds,
        },
      });
      if (error || !response.ok || !data) {
        throw new Error(extractErrorMessage(error, 'Failed to update bot access grants.'));
      }
      return data;
    },
    onSuccess: (updated) => {
      setGrantsEditId(null);
      setGrantsInput('');
      setBanner({
        tone: 'ok',
        text: `Updated bot grants for "${updated.name}" (${updated.allowed_bot_ids.length} bots).`,
      });
      void queryClient.invalidateQueries({ queryKey: CREDENTIALS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractErrorMessage(err, 'Failed to update bot access grants.'),
      });
    },
  });

  const revokeMutation = useMutation({
    mutationFn: async (credentialId: string): Promise<void> => {
      const { error, response } = await api.DELETE('/api/v1/credentials/{credentialId}', {
        params: {
          path: { credentialId },
          header: { 'Idempotency-Key': createIdempotencyKey('credential-revoke') },
        },
      });
      if (error || !response.ok) {
        throw new Error(extractErrorMessage(error, 'Failed to revoke credential.'));
      }
    },
    onSuccess: () => {
      setConfirmRevokeId(null);
      setBanner({
        tone: 'ok',
        text: 'Credential revoked. Bots can no longer use this entry.',
      });
      void queryClient.invalidateQueries({ queryKey: CREDENTIALS_QUERY_KEY });
    },
    onError: (err) => {
      setBanner({
        tone: 'error',
        text: extractErrorMessage(err, 'Failed to revoke credential.'),
      });
    },
  });

  const items = canRead ? (listQuery.data?.items ?? []) : [];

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
    if (items.length === 0 && !showCreateForm) {
      return 'empty';
    }
    return 'ready';
  }, [permissionsLoaded, canRead, online, listQuery.isLoading, listQuery.isError, items.length, showCreateForm]);

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-credentials" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-credentials" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="Unauthorized: you do not have permission to view credentials in this vault."
          />
        </div>
      </section>
    );
  }

  const errorMessage = extractErrorMessage(listQuery.error, 'Unable to load credentials vault.');

  return (
    <section data-testid="screen-credentials" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Credentials &amp; Saved Logins Vault</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Store, rotate, scope (`site_patterns`, `allowed_bot_ids`), and revoke encrypted
            credentials. Plaintext secrets are write-only and never returned or displayed.
          </p>
        </div>

        <PermissionGate require={{ obj: 'credential', act: 'write' }}>
          <Button
            variant="primary"
            data-testid="credential-new"
            disabled={!online}
            onClick={() => {
              setSecretInput('');
              setShowCreateForm((prev) => !prev);
            }}
          >
            {showCreateForm ? 'Close form' : 'New credential'}
          </Button>
        </PermissionGate>
      </header>

      {banner && (
        <div
          role={banner.tone === 'error' ? 'alert' : 'status'}
          data-testid="credential-action-banner"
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
        <Card data-testid="credential-create-form">
          <CardHeader>
            <CardTitle>Add encrypted credential</CardTitle>
            <CardDescription>
              Secret values are sealed server-side with KMS envelope encryption and cleared
              immediately from memory.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form
              className="grid gap-3 md:grid-cols-2"
              onSubmit={(event) => {
                event.preventDefault();
                if (!name.trim() || !secretInput) {
                  setBanner({ tone: 'error', text: 'Name and secret value are required.' });
                  return;
                }
                const payloadSecret = secretInput;
                setSecretInput('');
                let sealedPayload: Record<string, string>;
                try {
                  sealedPayload = buildCredentialPayload(kind, payloadSecret, usernameHint);
                } catch (err) {
                  setBanner({
                    tone: 'error',
                    text: extractErrorMessage(err, 'Invalid secret payload format.'),
                  });
                  return;
                }
                createMutation.mutate({
                  name: name.trim(),
                  kind,
                  scope,
                  sitePatterns: parseCsvList(sitePatternsInput),
                  usernameHint: usernameHint.trim(),
                  allowedBotIds: parseCsvList(allowedBotsInput),
                  payload: sealedPayload,
                });
              }}
            >
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Credential name</span>
                <Input
                  data-testid="credential-name-input"
                  placeholder="Acme ERP Staging"
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                />
              </label>
              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Kind</span>
                <select
                  aria-label="Credential kind"
                  data-testid="credential-kind-select"
                  value={kind}
                  onChange={(event) => setKind(event.target.value as CredentialKind)}
                  className="hugo-focus-ring border px-2.5 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    borderRadius: 'var(--hugo-radius-sm)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  {CREDENTIAL_KINDS.map((k) => (
                    <option key={k} value={k}>
                      {credentialKindLabel(k)}
                    </option>
                  ))}
                </select>
              </label>

              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Scope</span>
                <select
                  aria-label="Credential scope"
                  data-testid="credential-scope-select"
                  value={scope}
                  onChange={(event) => setScope(event.target.value as CredentialScope)}
                  className="hugo-focus-ring border px-2.5 py-2 text-sm"
                  style={{
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    borderRadius: 'var(--hugo-radius-sm)',
                    color: 'var(--hugo-ink-primary)',
                  }}
                >
                  <option value="user">Personal (user)</option>
                  <option value="bot">Bot-scoped (bot)</option>
                  {canAdmin && <option value="account">Org-wide (account)</option>}
                </select>
              </label>

              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Username hint (non-secret)</span>
                <Input
                  data-testid="credential-username-hint-input"
                  placeholder="ops@acme.test"
                  value={usernameHint}
                  onChange={(event) => setUsernameHint(event.target.value)}
                />
              </label>

              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Site patterns (comma-separated)</span>
                <Input
                  data-testid="credential-site-patterns-input"
                  placeholder="https://erp.acme.test/*"
                  value={sitePatternsInput}
                  onChange={(event) => setSitePatternsInput(event.target.value)}
                />
              </label>

              <label className="flex flex-col gap-1 text-sm">
                <span className="font-medium">Allowed bot IDs (comma-separated)</span>
                <Input
                  data-testid="credential-allowed-bots-input"
                  placeholder="01JBOTATLAS000000000000001"
                  value={allowedBotsInput}
                  onChange={(event) => setAllowedBotsInput(event.target.value)}
                />
              </label>

              <label className="flex flex-col gap-1 text-sm md:col-span-2">
                <span className="font-medium">Secret value (write-only, masked)</span>
                <Input
                  type="password"
                  autoComplete="new-password"
                  data-testid="credential-secret-input"
                  placeholder={secretPlaceholderForKind(kind)}
                  value={secretInput}
                  onChange={(event) => setSecretInput(event.target.value)}
                />
              </label>

              <div className="flex items-center gap-2 md:col-span-2">
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="credential-save"
                  disabled={createMutation.isPending}
                >
                  Save encrypted credential
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  onClick={() => {
                    setSecretInput('');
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
        emptyTitle="No credentials stored yet"
        emptyDescription="Add a site login or API token with scoped bot grants. Secrets are encrypted and never readable in the UI."
        errorMessage={errorMessage}
        onRetry={() => void listQuery.refetch()}
        retryTestId="credentials-retry"
      >
        <div className="space-y-3" data-testid="credential-list">
          {items.map((cred) => {
            const isRevoked = Boolean(cred.revoked_at);
            const ownerId = cred.owner_user_id || cred.created_by;
            const requiresAdmin =
              cred.scope === 'account' ||
              (cred.scope === 'user' &&
                Boolean(ownerId && currentUserId && ownerId !== currentUserId));
            const canMutateCred = canWrite && (!requiresAdmin || canAdmin);
            const mutationChecks = requiresAdmin
              ? [
                  { obj: 'credential', act: 'write' },
                  { obj: 'credential', act: 'admin' },
                ]
              : [{ obj: 'credential', act: 'write' }];

            return (
              <Card key={cred.id} data-testid={`credential-card-${cred.id}`}>
                <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
                  <div>
                    <CardTitle>{cred.name}</CardTitle>
                    <CardDescription>
                      {credentialKindLabel(cred.kind)} · {credentialScopeLabel(cred.scope)} · Key{' '}
                      {cred.key_version} · Version {cred.version}
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone={isRevoked ? 'error' : 'ok'}
                    label={isRevoked ? 'Revoked' : 'Active'}
                  />
                </CardHeader>
                <CardContent className="space-y-3">
                  <div
                    className="grid gap-2 text-xs md:grid-cols-3"
                    style={{ color: 'var(--hugo-ink-secondary)' }}
                  >
                    <div>
                      <strong>Username hint:</strong> {cred.username_hint ?? '—'}
                    </div>
                    <div>
                      <strong>Site patterns:</strong>{' '}
                      {cred.site_patterns.length > 0 ? cred.site_patterns.join(', ') : 'Any'}
                    </div>
                    <div>
                      <strong>Allowed bots:</strong>{' '}
                      {cred.allowed_bot_ids.length > 0 ? cred.allowed_bot_ids.join(', ') : 'None'}
                    </div>
                    <div>
                      <strong>Rotated at:</strong> {cred.rotated_at ?? 'Never rotated'}
                    </div>
                    <div>
                      <strong>Last used:</strong> {cred.last_used_at ?? 'Never used'}
                    </div>
                    <div>
                      <strong>Secret material:</strong> Masked (write-only)
                    </div>
                  </div>

                  {!isRevoked && (
                    <PermissionGate require={mutationChecks} match="all">
                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="credential-rotate"
                          disabled={!online}
                          onClick={() => {
                            setRotateSecretInput('');
                            setRotatingId(rotatingId === cred.id ? null : cred.id);
                          }}
                        >
                          Rotate secret
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid={`credential-grants-open-${cred.id}`}
                          disabled={!online}
                          onClick={() => {
                            if (grantsEditId === cred.id) {
                              setGrantsEditId(null);
                            } else {
                              setGrantsEditId(cred.id);
                              setGrantsInput(cred.allowed_bot_ids.join(', '));
                            }
                          }}
                        >
                          Edit bot grants
                        </Button>
                        {confirmRevokeId === cred.id ? (
                          <>
                            <Button
                              size="sm"
                              variant="danger"
                              data-testid="credential-revoke-confirm"
                              disabled={!online || revokeMutation.isPending}
                              onClick={() => revokeMutation.mutate(cred.id)}
                            >
                              Confirm revoke
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => setConfirmRevokeId(null)}
                            >
                              Cancel
                            </Button>
                          </>
                        ) : (
                          <Button
                            size="sm"
                            variant="danger"
                            data-testid="credential-revoke"
                            disabled={!online}
                            onClick={() => setConfirmRevokeId(cred.id)}
                          >
                            Revoke
                          </Button>
                        )}
                      </div>
                    </PermissionGate>
                  )}

                  {rotatingId === cred.id && canMutateCred && online && !isRevoked && (
                    <form
                      data-testid="credential-rotate-form"
                      className="flex flex-wrap items-end gap-2 border-t pt-3"
                      style={{ borderColor: 'var(--hugo-fill-border)' }}
                      onSubmit={(event) => {
                        event.preventDefault();
                        if (!rotateSecretInput) {
                          return;
                        }
                        const nextSecret = rotateSecretInput;
                        setRotateSecretInput('');
                        let rotatedPayload: Record<string, string>;
                        try {
                          rotatedPayload = buildCredentialPayload(
                            cred.kind,
                            nextSecret,
                            cred.username_hint,
                          );
                        } catch (err) {
                          setBanner({
                            tone: 'error',
                            text: extractErrorMessage(err, 'Invalid replacement secret format.'),
                          });
                          return;
                        }
                        rotateMutation.mutate({
                          credential: cred,
                          payload: rotatedPayload,
                        });
                      }}
                    >
                      <label className="flex min-w-[240px] flex-1 flex-col gap-1 text-sm">
                        <span className="font-medium">Replacement secret (write-only)</span>
                        <Input
                          type="password"
                          autoComplete="new-password"
                          data-testid="credential-rotate-secret-input"
                          placeholder={secretPlaceholderForKind(cred.kind)}
                          value={rotateSecretInput}
                          onChange={(event) => setRotateSecretInput(event.target.value)}
                        />
                      </label>
                      <Button
                        type="submit"
                        size="sm"
                        variant="primary"
                        data-testid="credential-rotate-submit"
                        disabled={rotateMutation.isPending}
                      >
                        Apply rotation
                      </Button>
                    </form>
                  )}

                  {grantsEditId === cred.id && canMutateCred && online && !isRevoked && (
                    <form
                      data-testid="credential-grants-form"
                      className="flex flex-wrap items-end gap-2 border-t pt-3"
                      style={{ borderColor: 'var(--hugo-fill-border)' }}
                      onSubmit={(event) => {
                        event.preventDefault();
                        grantsMutation.mutate({
                          credentialId: cred.id,
                          allowedBotIds: parseCsvList(grantsInput),
                        });
                      }}
                    >
                      <label className="flex min-w-[240px] flex-1 flex-col gap-1 text-sm">
                        <span className="font-medium">Allowed bot IDs (comma-separated)</span>
                        <Input
                          data-testid="credential-grants-input"
                          value={grantsInput}
                          onChange={(event) => setGrantsInput(event.target.value)}
                        />
                      </label>
                      <Button
                        type="submit"
                        size="sm"
                        variant="primary"
                        data-testid="credential-grants-save"
                        disabled={grantsMutation.isPending}
                      >
                        Save bot grants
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
