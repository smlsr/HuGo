import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  TeamPolicyBanner,
  useCurrentWorkspaceCapabilities,
} from '../team-permissions/MemberGovernanceWidgets';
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
import {
  useCreateMyByokKeyMutation,
  useCreateMyByokModelMutation,
  useDeleteMyByokModelMutation,
  useMyAvailableModelsQuery,
  useMyByokKeysQuery,
  useMyByokModelsQuery,
  useRevokeMyByokKeyMutation,
  useRotateMyByokKeyMutation,
  useUpdateMyByokModelMutation,
  type ByokProvider,
  type TieredSelectableModel,
} from './queries';
import { OVAL_INPUT_STYLE, PILL_PADDING_STYLE, RevealableIdLabel } from './RevealableIdLabel';

const PROVIDER_OPTIONS: readonly { readonly value: ByokProvider; readonly label: string }[] = [
  { value: 'openai', label: 'OpenAI' },
  { value: 'anthropic', label: 'Anthropic' },
  { value: 'google', label: 'Google Gemini' },
  { value: 'xai', label: 'xAI (Grok)' },
  { value: 'compat', label: 'OpenAI-Compatible' },
];

export interface PersonalByokModelsPanelProps {
  /** Compact variant suitable for embedding inside a Settings drawer/modal. */
  readonly compact?: boolean;
}

/**
 * Tier 3 User Personal BYOK Keys, Personal Models, and unified 3-Tier Bot-Selectable
 * Models overview. Exported directly so both `/settings/models` (S55) and the User Mode
 * Settings drawer can mount it cleanly.
 */
export function PersonalByokModelsPanel({ compact = false }: PersonalByokModelsPanelProps) {
  const perms = usePermissions();
  const online = useOnlineStatus();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('user_byok', 'read');
  const canWrite = permissionsLoaded && perms.hasPermission('user_byok', 'write');
  const capabilities = useCurrentWorkspaceCapabilities();
  const personalByokAllowed = capabilities ? capabilities.allow_personal_byok : true;

  const keysQuery = useMyByokKeysQuery(canRead && online);
  const modelsQuery = useMyByokModelsQuery(canRead && online);
  const availableQuery = useMyAvailableModelsQuery(canRead && online);

  const createKeyMut = useCreateMyByokKeyMutation();
  const rotateKeyMut = useRotateMyByokKeyMutation();
  const revokeKeyMut = useRevokeMyByokKeyMutation();
  const createModelMut = useCreateMyByokModelMutation();
  const updateModelMut = useUpdateMyByokModelMutation();
  const deleteModelMut = useDeleteMyByokModelMutation();

  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  // Add Personal Key form state (write-only API key wiped on submit/unmount/offline).
  const [showAddKeyForm, setShowAddKeyForm] = useState(false);
  const [newKeyProvider, setNewKeyProvider] = useState<ByokProvider>('openai');
  const [newKeyLabel, setNewKeyLabel] = useState('');
  const [newKeyBaseUrl, setNewKeyBaseUrl] = useState('');
  const [newKeySecret, setNewKeySecret] = useState('');

  // Rotate Personal Key inline state.
  const [rotatingKeyId, setRotatingKeyId] = useState<string | null>(null);
  const [rotateSecret, setRotateSecret] = useState('');

  // Add Personal Model form state.
  const [showAddModelForm, setShowAddModelForm] = useState(false);
  const [modelKeyId, setModelKeyId] = useState('');
  const [modelIdInput, setModelIdInput] = useState('');
  const [modelDisplayName, setModelDisplayName] = useState('');
  const [modelContextWindow, setModelContextWindow] = useState('128000');
  const [modelSupportsTools, setModelSupportsTools] = useState(true);
  const [modelSupportsVision, setModelSupportsVision] = useState(true);

  useEffect(() => {
    if (!personalByokAllowed) {
      setShowAddKeyForm(false);
      setShowAddModelForm(false);
      setNewKeySecret('');
    }
  }, [personalByokAllowed]);

  useEffect(() => {
    return () => {
      setNewKeySecret('');
      setRotateSecret('');
    };
  }, []);

  useEffect(() => {
    if (!online) {
      setNewKeySecret('');
      setRotateSecret('');
      setRotatingKeyId(null);
    }
  }, [online]);

  const keys = keysQuery.data?.items ?? [];
  const activeKeys = useMemo(() => keys.filter((k) => k.status === 'active'), [keys]);
  const models = modelsQuery.data?.items ?? [];
  const available = availableQuery.data;
  const personalTokensAllowed = available?.personal_tokens_allowed !== false;
  const canUsePersonalByok = personalTokensAllowed && personalByokAllowed;
  const cloudInferenceEnabled = available?.cloud_inference_enabled !== false;

  useEffect(() => {
    if (!personalTokensAllowed) {
      setShowAddKeyForm(false);
      setShowAddModelForm(false);
      setRotatingKeyId(null);
      setNewKeySecret('');
      setRotateSecret('');
    }
  }, [personalTokensAllowed]);

  useEffect(() => {
    const stillActive = activeKeys.some((k) => k.id === modelKeyId);
    if (!stillActive) {
      setModelKeyId(activeKeys[0]?.id ?? '');
    }
  }, [activeKeys, modelKeyId]);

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
    if (keysQuery.isLoading || modelsQuery.isLoading || availableQuery.isLoading) {
      return 'loading';
    }
    if (keysQuery.isError || modelsQuery.isError || availableQuery.isError) {
      return 'error';
    }
    const policyRestricted =
      available !== undefined &&
      (available.personal_tokens_allowed === false ||
        available.cloud_inference_enabled === false);
    const allEmpty =
      !policyRestricted &&
      keys.length === 0 &&
      models.length === 0 &&
      (available?.hugo_inference.length ?? 0) === 0 &&
      (available?.team_org.length ?? 0) === 0 &&
      (available?.personal_byok.length ?? 0) === 0;
    if (allEmpty && !showAddKeyForm) {
      return 'empty';
    }
    return 'ready';
  }, [
    permissionsLoaded,
    canRead,
    online,
    keysQuery.isLoading,
    modelsQuery.isLoading,
    availableQuery.isLoading,
    keysQuery.isError,
    modelsQuery.isError,
    availableQuery.isError,
    keys.length,
    models.length,
    available,
    showAddKeyForm,
  ]);

  const handleAddKeySubmit = async (e: FormEvent) => {
    e.preventDefault();
    setBanner(null);
    if (!newKeyLabel.trim() || !newKeySecret.trim()) {
      setBanner({ tone: 'warn', text: 'Enter both a key label and an API key.' });
      return;
    }
    try {
      await createKeyMut.mutateAsync({
        provider: newKeyProvider,
        label: newKeyLabel.trim(),
        api_key: newKeySecret.trim(),
        base_url: newKeyBaseUrl.trim() || undefined,
      });
      setNewKeySecret('');
      setNewKeyLabel('');
      setNewKeyBaseUrl('');
      setShowAddKeyForm(false);
      setBanner({
        tone: 'ok',
        text: 'Personal BYOK key encrypted and saved. Requests route directly to your provider.',
      });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to save personal BYOK key.',
      });
    }
  };

  const handleRotateKeySubmit = async (keyId: string) => {
    setBanner(null);
    if (!rotateSecret.trim()) {
      setBanner({ tone: 'warn', text: 'Enter a replacement API key to rotate.' });
      return;
    }
    try {
      await rotateKeyMut.mutateAsync({
        keyId,
        body: { api_key: rotateSecret.trim() },
      });
      setRotateSecret('');
      setRotatingKeyId(null);
      setBanner({ tone: 'ok', text: 'Personal BYOK key rotated and re-encrypted.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to rotate key.',
      });
    }
  };

  const handleRevokeKey = async (keyId: string) => {
    setBanner(null);
    try {
      await revokeKeyMut.mutateAsync(keyId);
      setBanner({ tone: 'ok', text: 'Personal BYOK key revoked and ciphertext scrubbed.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to revoke key.',
      });
    }
  };

  const handleAddModelSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setBanner(null);
    if (!modelKeyId || !modelIdInput.trim() || !modelDisplayName.trim()) {
      setBanner({
        tone: 'warn',
        text: 'Select a personal key and enter both a model name and upstream model identifier.',
      });
      return;
    }
    const parsedCtx = Number.parseInt(modelContextWindow, 10);
    try {
      await createModelMut.mutateAsync({
        key_id: modelKeyId,
        model_id: modelIdInput.trim(),
        display_name: modelDisplayName.trim(),
        enabled: true,
        supports_tools: modelSupportsTools,
        supports_vision: modelSupportsVision,
        context_window: Number.isFinite(parsedCtx) && parsedCtx > 0 ? parsedCtx : 128000,
      });
      setModelIdInput('');
      setModelDisplayName('');
      setShowAddModelForm(false);
      setBanner({
        tone: 'ok',
        text: 'Personal BYOK model added and now selectable from your bots.',
      });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to add personal model.',
      });
    }
  };

  const handleToggleModel = async (modelId: string, nextEnabled: boolean) => {
    setBanner(null);
    try {
      await updateModelMut.mutateAsync({
        modelId,
        body: { enabled: nextEnabled },
      });
      setBanner({
        tone: 'ok',
        text: nextEnabled ? 'Personal model enabled.' : 'Personal model disabled.',
      });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to update personal model.',
      });
    }
  };

  const handleDeleteModel = async (modelId: string) => {
    setBanner(null);
    try {
      await deleteModelMut.mutateAsync(modelId);
      setBanner({ tone: 'ok', text: 'Personal model deleted.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to delete personal model.',
      });
    }
  };

  if (!permissionsLoaded) {
    return (
      <div data-testid="personal-byok-panel">
        <ScreenState state="loading" />
      </div>
    );
  }

  if (!canRead) {
    return (
      <div data-testid="shell-forbidden">
        <ScreenState
          state="error"
          errorMessage="Forbidden: user_byok:read capability is required."
        />
      </div>
    );
  }

  const renderTierGroup = (
    title: string,
    description: string,
    badgeLabel: string,
    badgeTone: StatusTone,
    items: readonly TieredSelectableModel[],
    groupTestId: string,
    emptyText: string,
  ) => (
    <div
      data-testid={groupTestId}
      className="space-y-2 rounded-lg border p-3"
      style={{ borderColor: 'var(--hugo-border-subtle)' }}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="m-0 text-sm font-semibold">{title}</h3>
          <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
            {description}
          </p>
        </div>
        <span style={PILL_PADDING_STYLE}>
          <StatusPill tone={badgeTone} label={badgeLabel} />
        </span>
      </div>
      {items.length === 0 ? (
        <p className="m-0 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
          {emptyText}
        </p>
      ) : (
        <ul className="m-0 list-none space-y-1.5 p-0">
          {items.map((m) => (
            <li
              key={`${m.tier}:${m.model_ref}`}
              data-testid={`avail-model-${m.tier}-${m.model_ref}`}
              className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-sm"
              style={{ borderColor: 'var(--hugo-border-subtle)' }}
            >
              <div className="flex flex-wrap items-center gap-2">
                <RevealableIdLabel
                  label={m.display_name}
                  id={m.model_ref}
                  testId={`avail-model-label-${m.model_ref}`}
                />
                <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  via{' '}
                  <RevealableIdLabel
                    label={m.provider_display_name}
                    id={m.provider}
                    testId={`avail-provider-label-${m.model_ref}`}
                  />
                </span>
                {m.key_label && m.key_id ? (
                  <span className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    (Key:{' '}
                    <RevealableIdLabel
                      label={m.key_label}
                      id={m.key_id}
                      testId={`avail-key-label-${m.key_id}`}
                    />
                    )
                  </span>
                ) : null}
              </div>
              <div className="flex items-center gap-2">
                <span style={PILL_PADDING_STYLE}>
                  <StatusPill
                    tone={m.routing_plane === 'cloud_bifrost' ? 'info' : 'ok'}
                    label={
                      m.routing_plane === 'cloud_bifrost'
                        ? 'Cloud Bifrost (HuGo)'
                        : 'Direct to Provider'
                    }
                  />
                </span>
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  );

  return (
    <div data-testid="personal-byok-panel" className={compact ? 'space-y-3' : 'space-y-4'}>
      {banner ? (
        <div
          role="status"
          data-testid="my-byok-banner"
          className="rounded-md border px-3 py-2 text-sm"
          style={{ borderColor: 'var(--hugo-border-subtle)' }}
        >
          <span style={PILL_PADDING_STYLE}>
            <StatusPill tone={banner.tone} label={banner.text} />
          </span>
        </div>
      ) : null}

      <div
        data-testid="my-byok-boundary-banner"
        className="rounded-lg border px-3.5 py-2.5 text-xs"
        style={{ borderColor: 'var(--hugo-border-subtle)' }}
      >
        <strong>Routing boundary:</strong>{' '}
        {available?.bifrost_boundary_note ??
          'Only HuGo Inference routes through Cloud Bifrost. Personal BYOK and Team BYOK keys execute directly from your bot to your configured upstream provider.'}
      </div>

      {!personalTokensAllowed ? (
        <div
          role="alert"
          data-testid="personal-byok-disabled-banner"
          className="flex flex-wrap items-center gap-2 rounded-lg border px-3.5 py-2.5 text-xs"
          style={{
            borderColor: 'var(--hugo-status-warn)',
            backgroundColor: 'var(--hugo-surface-panel)',
          }}
        >
          <StatusPill
            tone="warn"
            label="Personal Tokens Disabled"
            className="whitespace-nowrap shrink-0"
            style={PILL_PADDING_STYLE}
          />
          <span>
            {available?.personal_tokens_policy_note ??
              'Personal BYOK tokens are disabled by Organization policy. Contact your Organization Admin to enable Personal BYOK or use approved Organization models.'}
          </span>
        </div>
      ) : !personalByokAllowed ? (
        <TeamPolicyBanner
          testId="byok-team-policy-disabled"
          title="Personal Models & BYOK are disabled by your Team"
          description="Your organization administrator has disabled adding personal BYOK keys and custom models. Use Team-enabled models or Cloud Inference per your organization policy."
        />
      ) : null}

      <ScreenState
        state={lifecycle}
        errorMessage={
          keysQuery.error instanceof Error
            ? keysQuery.error.message
            : modelsQuery.error instanceof Error
              ? modelsQuery.error.message
              : availableQuery.error instanceof Error
                ? availableQuery.error.message
                : 'Unable to load personal BYOK settings.'
        }
        emptyTitle="No personal BYOK keys or models yet"
        emptyDescription="Add a personal provider API key and configure your own models for direct-to-provider bot usage."
        onRetry={() => {
          void keysQuery.refetch();
          void modelsQuery.refetch();
          void availableQuery.refetch();
        }}
      >
        {available ? (
          <Card data-testid="my-available-models-card">
            <CardHeader>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <CardTitle>Models Available to Your Bots</CardTitle>
                  <CardDescription>
                    Signed in as{' '}
                    <RevealableIdLabel
                      label={available.user_display_name}
                      id={available.user_id}
                      testId="my-byok-user-label"
                    />{' '}
                    in{' '}
                    <RevealableIdLabel
                      label={available.account_name}
                      id={available.account_id}
                      testId="my-byok-account-label"
                    />{' '}
                    ({available.account_kind === 'org' ? 'Organization' : 'Personal'} workspace).
                  </CardDescription>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {available.account_kind === 'org' ? (
                    <span style={PILL_PADDING_STYLE}>
                      <StatusPill
                        tone={available.team_token_available ? 'ok' : 'warn'}
                        label={
                          available.team_token_available
                            ? 'Team/Org Token available'
                            : 'Team/Org Token unavailable'
                        }
                      />
                    </span>
                  ) : null}
                </div>
              </div>
            </CardHeader>
            <CardContent className="space-y-3">
              {renderTierGroup(
                'Tier 1 — HuGo Inference',
                'Platform-managed models served through the Cloud Bifrost router.',
                cloudInferenceEnabled ? 'Cloud Bifrost' : 'Disabled by Policy',
                cloudInferenceEnabled ? 'info' : 'warn',
                available.hugo_inference,
                'tier-group-hugo-inference',
                cloudInferenceEnabled
                  ? 'No HuGo Inference models enabled for this workspace.'
                  : 'HuGo Cloud Inference is disabled by your Plan or Organization policy.',
              )}
              {available.account_kind === 'org'
                ? renderTierGroup(
                    'Tier 2 — Team / Org Models',
                    'Team/Org Token and Team BYOK models explicitly enabled by your Team/Org Admin.',
                    available.team_byok_available
                      ? 'Org Token + Team BYOK'
                      : 'Org Admin Managed',
                    'ok',
                    available.team_org,
                    'tier-group-team-org',
                    'Your Team/Org Admin has not enabled shared Team/Org models yet.',
                  )
                : null}
              {renderTierGroup(
                'Tier 3 — Personal BYOK Models',
                'Models backed by your own personal provider keys. Always routed directly to the provider (never Cloud Bifrost).',
                personalTokensAllowed ? 'Direct to Provider' : 'Disabled by Org Policy',
                personalTokensAllowed ? 'ok' : 'warn',
                available.personal_byok,
                'tier-group-personal-byok',
                personalTokensAllowed
                  ? 'Add a personal BYOK key and model below to make it selectable from your bots.'
                  : 'Personal BYOK tokens are disabled by Organization policy.',
              )}
            </CardContent>
          </Card>
        ) : null}

        {/* Tier 3a: Personal BYOK Keys */}
        <Card data-testid="my-byok-keys-card">
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <CardTitle>Personal BYOK Provider Keys</CardTitle>
                <CardDescription>
                  Encrypted at rest with your personal scope. Keys are write-only and never pass
                  through Cloud Bifrost.
                </CardDescription>
              </div>
              <PermissionGate require={{ obj: 'user_byok', act: 'write' }}>
                <Button
                  size="sm"
                  data-testid="my-byok-key-add"
                  disabled={!online || !canWrite || !canUsePersonalByok}
                  onClick={() => setShowAddKeyForm((v) => !v)}
                >
                  {showAddKeyForm ? 'Cancel' : 'Add personal key'}
                </Button>
              </PermissionGate>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            {showAddKeyForm && canWrite && canUsePersonalByok ? (
              <form
                onSubmit={handleAddKeySubmit}
                data-testid="my-byok-key-form"
                className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2"
                style={{ borderColor: 'var(--hugo-border-subtle)' }}
              >
                <label className="flex flex-col gap-1 text-xs font-medium">
                  Provider
                  <select
                    data-testid="my-byok-key-provider"
                    value={newKeyProvider}
                    onChange={(e) => setNewKeyProvider(e.target.value as ByokProvider)}
                    className="h-9 border bg-transparent text-sm"
                    style={{
                      ...OVAL_INPUT_STYLE,
                      borderColor: 'var(--hugo-border-subtle)',
                    }}
                  >
                    {PROVIDER_OPTIONS.map((opt) => (
                      <option key={opt.value} value={opt.value}>
                        {opt.label}
                      </option>
                    ))}
                  </select>
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  Key label
                  <Input
                    data-testid="my-byok-key-label"
                    value={newKeyLabel}
                    onChange={(e) => setNewKeyLabel(e.target.value)}
                    placeholder="My Personal OpenAI Key"
                    style={OVAL_INPUT_STYLE}
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  API key (write-only)
                  <Input
                    type="password"
                    autoComplete="off"
                    data-testid="my-byok-key-secret"
                    value={newKeySecret}
                    onChange={(e) => setNewKeySecret(e.target.value)}
                    placeholder="sk-..."
                    style={OVAL_INPUT_STYLE}
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  Custom Base URL (optional)
                  <Input
                    data-testid="my-byok-key-baseurl"
                    value={newKeyBaseUrl}
                    onChange={(e) => setNewKeyBaseUrl(e.target.value)}
                    placeholder="https://api.openai.com/v1"
                    style={OVAL_INPUT_STYLE}
                  />
                </label>

                <div className="flex items-center justify-end gap-2 sm:col-span-2">
                  <Button
                    type="submit"
                    size="sm"
                    data-testid="my-byok-key-submit"
                    disabled={!online || createKeyMut.isPending}
                  >
                    {createKeyMut.isPending ? 'Saving...' : 'Save personal key'}
                  </Button>
                </div>
              </form>
            ) : null}

            {keys.length === 0 ? (
              <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                No personal BYOK keys configured yet.
              </p>
            ) : (
              <ul className="m-0 list-none space-y-2 p-0">
                {keys.map((k) => (
                  <li
                    key={k.id}
                    data-testid={`my-byok-key-row-${k.id}`}
                    className="space-y-2 rounded-lg border p-3"
                    style={{ borderColor: 'var(--hugo-border-subtle)' }}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <RevealableIdLabel
                            label={k.label}
                            id={k.id}
                            testId={`my-byok-key-name-${k.id}`}
                          />
                          <span style={PILL_PADDING_STYLE}>
                            <StatusPill
                              tone={k.status === 'active' ? 'ok' : 'idle'}
                              label={k.status === 'active' ? 'Active' : 'Revoked'}
                            />
                          </span>
                          <span style={PILL_PADDING_STYLE}>
                            <StatusPill tone="info" label="Direct to Provider" />
                          </span>
                        </div>
                        <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Provider:{' '}
                          <RevealableIdLabel
                            label={k.provider_display_name}
                            id={k.provider}
                            testId={`my-byok-key-provider-name-${k.id}`}
                          />{' '}
                          &middot; Fingerprint: <code>{k.fingerprint}</code>
                        </div>
                      </div>

                      {k.status === 'active' ? (
                        <PermissionGate require={{ obj: 'user_byok', act: 'write' }}>
                          <div className="flex items-center gap-2">
                            <Button
                              size="sm"
                              variant="outline"
                              data-testid={`my-byok-key-rotate-${k.id}`}
                              disabled={!online || !canWrite || !canUsePersonalByok}
                              onClick={() => {
                                setRotatingKeyId((cur) => (cur === k.id ? null : k.id));
                                setRotateSecret('');
                              }}
                            >
                              Rotate
                            </Button>
                            <Button
                              size="sm"
                              variant="danger"
                              data-testid={`my-byok-key-revoke-${k.id}`}
                              disabled={!online || !canWrite || revokeKeyMut.isPending}
                              onClick={() => void handleRevokeKey(k.id)}
                            >
                              Revoke
                            </Button>
                          </div>
                        </PermissionGate>
                      ) : null}
                    </div>

                    {rotatingKeyId === k.id && canWrite ? (
                      <div className="flex flex-wrap items-center gap-2 pt-1">
                        <Input
                          type="password"
                          autoComplete="off"
                          data-testid={`my-byok-key-rotate-input-${k.id}`}
                          value={rotateSecret}
                          onChange={(e) => setRotateSecret(e.target.value)}
                          placeholder="Enter new API key"
                          style={OVAL_INPUT_STYLE}
                        />
                        <Button
                          size="sm"
                          data-testid={`my-byok-key-rotate-save-${k.id}`}
                          disabled={!online || rotateKeyMut.isPending}
                          onClick={() => void handleRotateKeySubmit(k.id)}
                        >
                          Save rotation
                        </Button>
                      </div>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>

        {/* Tier 3b: Personal BYOK Models */}
        <Card data-testid="my-byok-models-card">
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <CardTitle>Personal BYOK Models</CardTitle>
                <CardDescription>
                  Register the models you want available on your bots using your personal keys.
                </CardDescription>
              </div>
              <PermissionGate require={{ obj: 'user_byok', act: 'write' }}>
                <Button
                  size="sm"
                  data-testid="my-byok-model-add"
                  disabled={!online || !canWrite || !canUsePersonalByok || activeKeys.length === 0}
                  onClick={() => setShowAddModelForm((v) => !v)}
                >
                  {showAddModelForm ? 'Cancel' : 'Add personal model'}
                </Button>
              </PermissionGate>
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            {showAddModelForm && canWrite && canUsePersonalByok ? (
              <form
                onSubmit={handleAddModelSubmit}
                data-testid="my-byok-model-form"
                className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2"
                style={{ borderColor: 'var(--hugo-border-subtle)' }}
              >
                <label className="flex flex-col gap-1 text-xs font-medium">
                  Personal key
                  <select
                    data-testid="my-byok-model-key"
                    value={modelKeyId}
                    onChange={(e) => setModelKeyId(e.target.value)}
                    className="h-9 border bg-transparent text-sm"
                    style={{
                      ...OVAL_INPUT_STYLE,
                      borderColor: 'var(--hugo-border-subtle)',
                    }}
                  >
                    {activeKeys.map((k) => (
                      <option key={k.id} value={k.id}>
                        {k.label} ({k.provider_display_name})
                      </option>
                    ))}
                  </select>
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  Display name
                  <Input
                    data-testid="my-byok-model-display-name"
                    value={modelDisplayName}
                    onChange={(e) => setModelDisplayName(e.target.value)}
                    placeholder="My GPT-4.1"
                    style={OVAL_INPUT_STYLE}
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  Upstream model identifier
                  <Input
                    data-testid="my-byok-model-id"
                    value={modelIdInput}
                    onChange={(e) => setModelIdInput(e.target.value)}
                    placeholder="gpt-4.1"
                    style={OVAL_INPUT_STYLE}
                  />
                </label>

                <label className="flex flex-col gap-1 text-xs font-medium">
                  Context window (tokens)
                  <Input
                    type="number"
                    data-testid="my-byok-model-context"
                    value={modelContextWindow}
                    onChange={(e) => setModelContextWindow(e.target.value)}
                    style={OVAL_INPUT_STYLE}
                  />
                </label>

                <div className="flex flex-wrap items-center gap-4 text-xs sm:col-span-2">
                  <label className="inline-flex items-center gap-1.5">
                    <input
                      type="checkbox"
                      checked={modelSupportsTools}
                      onChange={(e) => setModelSupportsTools(e.target.checked)}
                    />
                    Tool calling
                  </label>
                  <label className="inline-flex items-center gap-1.5">
                    <input
                      type="checkbox"
                      checked={modelSupportsVision}
                      onChange={(e) => setModelSupportsVision(e.target.checked)}
                    />
                    Vision
                  </label>
                  <div className="ml-auto">
                    <Button
                      type="submit"
                      size="sm"
                      data-testid="my-byok-model-submit"
                      disabled={!online || createModelMut.isPending}
                    >
                      {createModelMut.isPending ? 'Adding...' : 'Add personal model'}
                    </Button>
                  </div>
                </div>
              </form>
            ) : null}

            {models.length === 0 ? (
              <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                No personal BYOK models configured yet.
              </p>
            ) : (
              <ul className="m-0 list-none space-y-2 p-0">
                {models.map((m) => (
                  <li
                    key={m.id}
                    data-testid={`my-byok-model-row-${m.id}`}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3"
                    style={{ borderColor: 'var(--hugo-border-subtle)' }}
                  >
                    <div className="space-y-0.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <RevealableIdLabel
                          label={m.display_name}
                          id={m.model_ref}
                          testId={`my-byok-model-name-${m.id}`}
                        />
                        <span style={PILL_PADDING_STYLE}>
                          <StatusPill
                            tone={m.enabled ? 'ok' : 'idle'}
                            label={m.enabled ? 'Enabled' : 'Disabled'}
                          />
                        </span>
                        <span style={PILL_PADDING_STYLE}>
                          <StatusPill tone="info" label="Direct to Provider" />
                        </span>
                      </div>
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Provider:{' '}
                        <RevealableIdLabel
                          label={m.provider_display_name}
                          id={m.provider}
                          testId={`my-byok-model-provider-${m.id}`}
                        />{' '}
                        &middot; Key:{' '}
                        <RevealableIdLabel
                          label={m.key_label}
                          id={m.key_id}
                          testId={`my-byok-model-key-label-${m.id}`}
                        />{' '}
                        &middot; {m.context_window.toLocaleString()} ctx
                      </div>
                    </div>

                    <PermissionGate require={{ obj: 'user_byok', act: 'write' }}>
                      <div className="flex items-center gap-2">
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid={`my-byok-model-toggle-${m.id}`}
                          disabled={!online || !canWrite || !canUsePersonalByok || updateModelMut.isPending}
                          onClick={() => void handleToggleModel(m.id, !m.enabled)}
                        >
                          {m.enabled ? 'Disable' : 'Enable'}
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          data-testid={`my-byok-model-delete-${m.id}`}
                          disabled={!online || !canWrite || deleteModelMut.isPending}
                          onClick={() => void handleDeleteModel(m.id)}
                        >
                          Delete
                        </Button>
                      </div>
                    </PermissionGate>
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>
      </ScreenState>

      {lifecycle === 'empty' ? (
        <PermissionGate require={{ obj: 'user_byok', act: 'write' }}>
          <div className="flex justify-center">
            <Button
              size="sm"
              data-testid="my-byok-key-add"
              disabled={!online || !canWrite || !canUsePersonalByok}
              onClick={() => setShowAddKeyForm(true)}
            >
              Add Personal Key
            </Button>
          </div>
        </PermissionGate>
      ) : null}
    </div>
  );
}
