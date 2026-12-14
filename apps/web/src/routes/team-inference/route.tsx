import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { Link } from '@tanstack/react-router';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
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
import { OVAL_INPUT_STYLE, PILL_PADDING_STYLE, RevealableIdLabel } from '../byok/RevealableIdLabel';
import type { ByokProvider } from '../byok/queries';
import {
  TeamInferenceOrgRequiredError,
  useCreateTeamByokKeyMutation,
  useRevokeTeamByokKeyMutation,
  useRotateTeamByokKeyMutation,
  useTeamInferenceConfigQuery,
  useUpdateTeamInferenceConfigMutation,
} from './queries';

const TEAM_BYOK_PROVIDERS: readonly { readonly value: ByokProvider; readonly label: string }[] = [
  { value: 'openai', label: 'OpenAI' },
  { value: 'anthropic', label: 'Anthropic' },
  { value: 'google', label: 'Google Gemini' },
  { value: 'xai', label: 'xAI (Grok)' },
  { value: 'compat', label: 'OpenAI-Compatible' },
];

function formatMicrosUSD(micros: number): string {
  return `$${(micros / 1_000_000).toFixed(2)}`;
}

/**
 * S54 — Team / Org Inference & BYOK Governance (`/portal/team-inference`).
 * Allows Team/Org Admins to manage:
 *  - Team/Org Token availability & monthly allowance
 *  - Team BYOK provider keys (write-only, direct-to-provider, never Cloud Bifrost)
 *  - Explicit Enabled Models allowlist governing what Org members can use
 */
export function TeamInferenceRoute() {
  const perms = usePermissions();
  const online = useOnlineStatus();

  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('team_inference', 'read');
  const canAdmin = permissionsLoaded && perms.hasPermission('team_inference', 'admin');

  const configQuery = useTeamInferenceConfigQuery(canRead && online);
  const updateMut = useUpdateTeamInferenceConfigMutation();
  const createKeyMut = useCreateTeamByokKeyMutation();
  const rotateKeyMut = useRotateTeamByokKeyMutation();
  const revokeKeyMut = useRevokeTeamByokKeyMutation();

  const cfg = configQuery.data;

  // Local editable policy draft synchronized from fetched config.
  const [cloudInferenceEnabled, setCloudInferenceEnabled] = useState(true);
  const [allowPersonalByok, setAllowPersonalByok] = useState(true);
  const [teamTokenEnabled, setTeamTokenEnabled] = useState(true);
  const [teamByokEnabled, setTeamByokEnabled] = useState(true);
  const [budgetUSDInput, setBudgetUSDInput] = useState('250');
  const [enabledModelsDraft, setEnabledModelsDraft] = useState<string[]>([]);
  const [dirty, setDirty] = useState(false);

  // Add Team BYOK key form (write-only secret wiped on submit/unmount/offline).
  const [showAddKeyForm, setShowAddKeyForm] = useState(false);
  const [newKeyProvider, setNewKeyProvider] = useState<ByokProvider>('openai');
  const [newKeyLabel, setNewKeyLabel] = useState('');
  const [newKeyBaseUrl, setNewKeyBaseUrl] = useState('');
  const [newKeySecret, setNewKeySecret] = useState('');

  // Rotate inline form.
  const [rotatingKeyId, setRotatingKeyId] = useState<string | null>(null);
  const [rotateSecret, setRotateSecret] = useState('');

  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);
  const [initializedAccountId, setInitializedAccountId] = useState<string | null>(null);

  useEffect(() => {
    if (!cfg) {
      return;
    }
    if (dirty && initializedAccountId === cfg.account_id) {
      return;
    }
    setCloudInferenceEnabled(cfg.cloud_inference_enabled !== false);
    setAllowPersonalByok(cfg.allow_personal_byok !== false);
    setTeamTokenEnabled(cfg.team_token_enabled);
    setTeamByokEnabled(cfg.team_byok_enabled);
    setBudgetUSDInput(
      cfg.monthly_budget_micros === 0
        ? '0'
        : String(Number((cfg.monthly_budget_micros / 1_000_000).toFixed(6))),
    );
    const catalogEnabledRefs = (cfg.available_catalog_models ?? [])
      .filter((m) => m.enabled)
      .map((m) => m.model_ref);
    const catalogSet = new Set(
      (cfg.available_catalog_models ?? []).map((m) => m.model_ref.toLowerCase()),
    );
    const extraCustomRefs = (cfg.enabled_models ?? []).filter((raw) => {
      const lower = raw.trim().toLowerCase();
      if (!lower || catalogSet.has(lower)) {
        return false;
      }
      if (catalogSet.has(`cloud:${lower}`)) {
        return false;
      }
      return !(cfg.available_catalog_models ?? []).some(
        (m) =>
          m.model_ref.toLowerCase() === lower ||
          m.model_ref.toLowerCase().replace(/^cloud:/, '') === lower.replace(/^cloud:/, ''),
      );
    });
    setEnabledModelsDraft(Array.from(new Set([...catalogEnabledRefs, ...extraCustomRefs])));
    setInitializedAccountId(cfg.account_id);
    setDirty(false);
  }, [cfg, dirty, initializedAccountId]);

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

  const isPersonalAccountError = configQuery.error instanceof TeamInferenceOrgRequiredError;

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
    if (configQuery.isLoading) {
      return 'loading';
    }
    if (configQuery.isError) {
      return 'error';
    }
    if (!cfg) {
      return 'empty';
    }
    return 'ready';
  }, [permissionsLoaded, canRead, online, configQuery.isLoading, configQuery.isError, cfg]);

  const toggleCatalogModel = (modelRef: string) => {
    if (!canAdmin) {
      return;
    }
    setDirty(true);
    setEnabledModelsDraft((prev) =>
      prev.includes(modelRef) ? prev.filter((item) => item !== modelRef) : [...prev, modelRef],
    );
  };

  const handleSavePolicy = async () => {
    if (!cfg || !canAdmin) {
      return;
    }
    setBanner(null);
    const trimmedBudget = budgetUSDInput.trim();
    const parsedUSD = Number(trimmedBudget);
    if (
      !trimmedBudget ||
      !/^\d+(\.\d+)?$/.test(trimmedBudget) ||
      !Number.isFinite(parsedUSD) ||
      parsedUSD < 0
    ) {
      setBanner({
        tone: 'warn',
        text: 'Enter a valid non-negative USD budget amount (or 0 for unlimited).',
      });
      return;
    }
    const micros = Math.round(parsedUSD * 1_000_000);
    try {
      await updateMut.mutateAsync({
        cloud_inference_enabled: cloudInferenceEnabled,
        allow_personal_byok: allowPersonalByok,
        team_token_enabled: teamTokenEnabled,
        team_byok_enabled: teamByokEnabled,
        monthly_budget_micros: micros,
        enabled_models: enabledModelsDraft,
        expected_version: cfg.version,
      });
      setDirty(false);
      setBanner({
        tone: 'ok',
        text: 'Team/Org inference policy saved. Member model access updated immediately.',
      });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Failed to save Team/Org policy.',
      });
    }
  };

  const handleAddKeySubmit = async (e: FormEvent) => {
    e.preventDefault();
    setBanner(null);
    if (!newKeyLabel.trim() || !newKeySecret.trim()) {
      setBanner({ tone: 'warn', text: 'Enter both a Team key label and an API key.' });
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
        text: 'Team BYOK key encrypted and saved (direct-to-provider; never enters Cloud Bifrost).',
      });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to save Team BYOK key.',
      });
    }
  };

  const handleRotateKey = async (keyId: string) => {
    setBanner(null);
    if (!rotateSecret.trim()) {
      setBanner({ tone: 'warn', text: 'Enter a replacement API key to rotate.' });
      return;
    }
    try {
      await rotateKeyMut.mutateAsync({ keyId, body: { api_key: rotateSecret.trim() } });
      setRotateSecret('');
      setRotatingKeyId(null);
      setBanner({ tone: 'ok', text: 'Team BYOK key rotated and re-encrypted.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to rotate Team BYOK key.',
      });
    }
  };

  const handleRevokeKey = async (keyId: string) => {
    setBanner(null);
    try {
      await revokeKeyMut.mutateAsync(keyId);
      setBanner({ tone: 'ok', text: 'Team BYOK key revoked and ciphertext scrubbed.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to revoke Team BYOK key.',
      });
    }
  };

  if (!permissionsLoaded) {
    return (
      <section data-testid="screen-team-inference" className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (!canRead) {
    return (
      <section data-testid="screen-team-inference" className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="Forbidden: team_inference:read capability is required."
          />
        </div>
      </section>
    );
  }

  return (
    <section data-testid="screen-team-inference" className="space-y-4">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">Team / Org Inference &amp; BYOK</h1>
          <p className="m-0 mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Manage your organization&apos;s shared Team/Org Token allowance, Team BYOK keys, and the
            exact models enabled for Team members.
          </p>
        </div>
        {cfg ? (
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-sm font-medium">
              Org:{' '}
              <RevealableIdLabel
                label={cfg.account_name}
                id={cfg.account_id}
                testId="team-inference-org-label"
              />
            </span>
            <span style={PILL_PADDING_STYLE}>
              <StatusPill
                tone={cfg.team_token_available ? 'ok' : 'warn'}
                label={
                  cfg.team_token_available
                    ? 'Team/Org Token available'
                    : 'Team/Org Token disabled'
                }
                className="whitespace-nowrap shrink-0"
              />
            </span>
            <span style={PILL_PADDING_STYLE}>
              <StatusPill
                data-testid="team-personal-tokens-pill"
                tone={cfg.allow_personal_byok !== false ? 'info' : 'warn'}
                label={
                  cfg.allow_personal_byok !== false
                    ? 'Personal Tokens Allowed'
                    : 'Personal Tokens Disabled'
                }
                className="whitespace-nowrap shrink-0"
              />
            </span>
          </div>
        ) : null}
      </header>

      <div
        data-testid="team-inference-boundary-banner"
        className="rounded-lg border px-3.5 py-2.5 text-xs"
        style={{ borderColor: 'var(--hugo-border-subtle)' }}
      >
        <strong>Cloud Bifrost Boundary:</strong> Team/Org Token usage executes HuGo Inference via
        Cloud Bifrost. Team BYOK keys NEVER enter Cloud Bifrost and execute directly from member
        bots to the configured upstream provider.
      </div>

      {banner ? (
        <div
          role="status"
          data-testid="team-inference-banner"
          className="rounded-md border px-3 py-2 text-sm"
          style={{ borderColor: 'var(--hugo-border-subtle)' }}
        >
          <span style={PILL_PADDING_STYLE}>
            <StatusPill tone={banner.tone} label={banner.text} />
          </span>
        </div>
      ) : null}

      {isPersonalAccountError ? (
        <Card data-testid="team-inference-org-only-notice">
          <CardHeader>
            <CardTitle>Organization account required</CardTitle>
            <CardDescription>
              Team/Org Token governance and Team BYOK keys apply to organization workspaces. On a
              personal account, manage your own keys and models in Personal BYOK settings.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <Link to="/settings/models" data-testid="team-inference-goto-personal-byok">
              Open Personal BYOK &amp; Bot Models
            </Link>
          </CardContent>
        </Card>
      ) : (
        <ScreenState
          state={lifecycle}
          errorMessage={
            configQuery.error instanceof Error
              ? configQuery.error.message
              : 'Unable to load Team/Org inference configuration.'
          }
          emptyTitle="No Team/Org inference policy configured"
          emptyDescription="Configure Team/Org Token availability and enabled models for your members."
          onRetry={() => void configQuery.refetch()}
        >
          {cfg ? (
            <>
              {/* Team/Org Token & Governance Card */}
              <Card data-testid="team-inference-policy-card">
                <CardHeader>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <CardTitle>Team / Org Token &amp; BYOK Policy</CardTitle>
                      <CardDescription>
                        Control whether Org members can draw from the shared Team/Org Token and Team
                        BYOK keys. Remaining monthly budget:{' '}
                        <strong>
                          {cfg.monthly_budget_micros > 0
                            ? formatMicrosUSD(cfg.remaining_budget_micros)
                            : 'Unlimited'}
                        </strong>
                        .
                      </CardDescription>
                    </div>
                    <PermissionGate require={{ obj: 'team_inference', act: 'admin' }}>
                      <Button
                        size="sm"
                        data-testid="team-inference-save"
                        disabled={!online || !canAdmin || !dirty || updateMut.isPending}
                        onClick={() => void handleSavePolicy()}
                      >
                        {updateMut.isPending ? 'Saving...' : 'Save Team Policy'}
                      </Button>
                    </PermissionGate>
                  </div>
                </CardHeader>
                <CardContent className="space-y-4">
                  {cfg.plan_cloud_inference_enabled === false && (
                    <div
                      data-testid="team-plan-cloud-disabled-notice"
                      className="rounded-md border px-3 py-2 text-xs"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        backgroundColor: 'var(--hugo-surface-panel)',
                      }}
                    >
                      <strong>Plan Restriction:</strong> This organization&apos;s current
                      subscription plan does not include HuGo Cloud Inference. Members can still
                      use Team BYOK or Personal BYOK if allowed below.
                    </div>
                  )}
                  <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                    <label className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        data-testid="team-cloud-inference-toggle"
                        checked={cloudInferenceEnabled}
                        disabled={!canAdmin || !online || cfg.plan_cloud_inference_enabled === false}
                        onChange={(e) => {
                          setCloudInferenceEnabled(e.target.checked);
                          setDirty(true);
                        }}
                      />
                      <span>Enable HuGo Cloud Inference (Bifrost)</span>
                    </label>

                    <label className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        data-testid="team-personal-tokens-toggle"
                        checked={allowPersonalByok}
                        disabled={!canAdmin || !online}
                        onChange={(e) => {
                          setAllowPersonalByok(e.target.checked);
                          setDirty(true);
                        }}
                      />
                      <span>Allow Personal BYOK Tokens</span>
                    </label>

                    <label className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        data-testid="team-token-toggle"
                        checked={teamTokenEnabled}
                        disabled={!canAdmin || !online}
                        onChange={(e) => {
                          setTeamTokenEnabled(e.target.checked);
                          setDirty(true);
                        }}
                      />
                      <span>Enable Team/Org Token (HuGo Inference)</span>
                    </label>

                    <label className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        data-testid="team-byok-toggle"
                        checked={teamByokEnabled}
                        disabled={!canAdmin || !online}
                        onChange={(e) => {
                          setTeamByokEnabled(e.target.checked);
                          setDirty(true);
                        }}
                      />
                      <span>Enable Team BYOK (Direct to Provider)</span>
                    </label>

                    <label className="flex flex-col gap-1 text-xs font-medium sm:col-span-2 lg:col-span-1">
                      Monthly Team Token Budget (USD, 0 = unlimited)
                      <Input
                        type="number"
                        min={0}
                        step="1"
                        data-testid="team-budget-input"
                        value={budgetUSDInput}
                        disabled={!canAdmin || !online}
                        onChange={(e) => {
                          setBudgetUSDInput(e.target.value);
                          setDirty(true);
                        }}
                        style={OVAL_INPUT_STYLE}
                      />
                    </label>
                  </div>
                </CardContent>
              </Card>

              {/* Org Enabled Models Allowlist Card */}
              <Card data-testid="team-enabled-models-card">
                <CardHeader>
                  <CardTitle>Models Enabled by Team / Org Admin</CardTitle>
                  <CardDescription>
                    Org members can only run HuGo Inference and Team BYOK models enabled below.
                    Hover any name to see its ID or click to toggle ID view.
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-2">
                  <ul className="m-0 list-none space-y-2 p-0">
                    {(cfg.available_catalog_models ?? []).map((m) => {
                      const isChecked = (enabledModelsDraft ?? []).includes(m.model_ref);
                      return (
                        <li
                          key={m.model_ref}
                          data-testid={`team-model-row-${m.model_ref}`}
                          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3 py-2.5"
                          style={{ borderColor: 'var(--hugo-border-subtle)' }}
                        >
                          <div className="flex flex-wrap items-center gap-3">
                            <input
                              type="checkbox"
                              aria-label={`Enable ${m.display_name}`}
                              data-testid={`team-model-toggle-${m.model_ref}`}
                              checked={isChecked}
                              disabled={!canAdmin || !online}
                              onChange={() => toggleCatalogModel(m.model_ref)}
                            />
                            <div>
                              <div className="flex flex-wrap items-center gap-2 text-sm">
                                <RevealableIdLabel
                                  label={m.display_name}
                                  id={m.model_ref}
                                  testId={`team-model-label-${m.model_ref}`}
                                />
                                <span
                                  className="text-xs"
                                  style={{ color: 'var(--hugo-ink-secondary)' }}
                                >
                                  via{' '}
                                  <RevealableIdLabel
                                    label={m.provider_display_name}
                                    id={m.provider}
                                    testId={`team-model-provider-${m.model_ref}`}
                                  />
                                </span>
                                {m.key_label && m.key_id ? (
                                  <span
                                    className="text-xs"
                                    style={{ color: 'var(--hugo-ink-secondary)' }}
                                  >
                                    (Key:{' '}
                                    <RevealableIdLabel
                                      label={m.key_label}
                                      id={m.key_id}
                                      testId={`team-model-key-${m.key_id}`}
                                    />
                                    )
                                  </span>
                                ) : null}
                              </div>
                            </div>
                          </div>

                          <div className="flex flex-wrap items-center gap-2">
                            <span style={PILL_PADDING_STYLE}>
                              <StatusPill
                                tone={m.routing_plane === 'cloud_bifrost' ? 'info' : 'ok'}
                                label={
                                  m.routing_plane === 'cloud_bifrost'
                                    ? 'Cloud Bifrost (HuGo)'
                                    : 'Direct to Provider (Team BYOK)'
                                }
                              />
                            </span>
                            <span style={PILL_PADDING_STYLE}>
                              <StatusPill
                                tone={isChecked ? 'ok' : 'idle'}
                                label={isChecked ? 'Enabled' : 'Disabled'}
                              />
                            </span>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                </CardContent>
              </Card>

              {/* Team BYOK Provider Keys Card */}
              <Card data-testid="team-byok-keys-card">
                <CardHeader>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <CardTitle>Team BYOK Provider Keys</CardTitle>
                      <CardDescription>
                        Organization-owned provider keys encrypted at rest. Write-only, never echoed
                        back, and strictly isolated from Cloud Bifrost.
                      </CardDescription>
                    </div>
                    <PermissionGate require={{ obj: 'team_inference', act: 'admin' }}>
                      <Button
                        size="sm"
                        data-testid="team-byok-key-add"
                        disabled={!online || !canAdmin}
                        onClick={() => setShowAddKeyForm((v) => !v)}
                      >
                        {showAddKeyForm ? 'Cancel' : 'Add Team BYOK key'}
                      </Button>
                    </PermissionGate>
                  </div>
                </CardHeader>
                <CardContent className="space-y-3">
                  {showAddKeyForm && canAdmin ? (
                    <form
                      onSubmit={handleAddKeySubmit}
                      data-testid="team-byok-key-form"
                      className="grid gap-3 rounded-lg border p-3 sm:grid-cols-2"
                      style={{ borderColor: 'var(--hugo-border-subtle)' }}
                    >
                      <label className="flex flex-col gap-1 text-xs font-medium">
                        Provider
                        <select
                          data-testid="team-byok-key-provider"
                          value={newKeyProvider}
                          onChange={(e) => setNewKeyProvider(e.target.value as ByokProvider)}
                          className="h-9 border bg-transparent text-sm"
                          style={{
                            ...OVAL_INPUT_STYLE,
                            borderColor: 'var(--hugo-border-subtle)',
                          }}
                        >
                          {TEAM_BYOK_PROVIDERS.map((opt) => (
                            <option key={opt.value} value={opt.value}>
                              {opt.label}
                            </option>
                          ))}
                        </select>
                      </label>

                      <label className="flex flex-col gap-1 text-xs font-medium">
                        Key label
                        <Input
                          data-testid="team-byok-key-label"
                          value={newKeyLabel}
                          onChange={(e) => setNewKeyLabel(e.target.value)}
                          placeholder="Acme Production OpenAI Key"
                          style={OVAL_INPUT_STYLE}
                        />
                      </label>

                      <label className="flex flex-col gap-1 text-xs font-medium">
                        API key (write-only)
                        <Input
                          type="password"
                          autoComplete="off"
                          data-testid="team-byok-key-secret"
                          value={newKeySecret}
                          onChange={(e) => setNewKeySecret(e.target.value)}
                          placeholder="sk-..."
                          style={OVAL_INPUT_STYLE}
                        />
                      </label>

                      <label className="flex flex-col gap-1 text-xs font-medium">
                        Custom Base URL (optional)
                        <Input
                          data-testid="team-byok-key-baseurl"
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
                          data-testid="team-byok-key-submit"
                          disabled={!online || createKeyMut.isPending}
                        >
                          {createKeyMut.isPending ? 'Saving...' : 'Save Team key'}
                        </Button>
                      </div>
                    </form>
                  ) : null}

                  {cfg.byok_keys.length === 0 ? (
                    <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      No Team BYOK keys configured yet.
                    </p>
                  ) : (
                    <ul className="m-0 list-none space-y-2 p-0">
                      {cfg.byok_keys.map((k) => (
                        <li
                          key={k.id}
                          data-testid={`team-byok-key-row-${k.id}`}
                          className="space-y-2 rounded-lg border p-3"
                          style={{ borderColor: 'var(--hugo-border-subtle)' }}
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="space-y-0.5">
                              <div className="flex flex-wrap items-center gap-2">
                                <RevealableIdLabel
                                  label={k.label}
                                  id={k.id}
                                  testId={`team-byok-key-name-${k.id}`}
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
                              <div
                                className="text-xs"
                                style={{ color: 'var(--hugo-ink-secondary)' }}
                              >
                                Provider:{' '}
                                <RevealableIdLabel
                                  label={k.provider_display_name}
                                  id={k.provider}
                                  testId={`team-byok-key-provider-${k.id}`}
                                />{' '}
                                &middot; Fingerprint: <code>{k.fingerprint}</code>
                              </div>
                            </div>

                            {k.status === 'active' ? (
                              <PermissionGate require={{ obj: 'team_inference', act: 'admin' }}>
                                <div className="flex items-center gap-2">
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    data-testid={`team-byok-key-rotate-${k.id}`}
                                    disabled={!online || !canAdmin}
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
                                    data-testid={`team-byok-key-revoke-${k.id}`}
                                    disabled={!online || !canAdmin || revokeKeyMut.isPending}
                                    onClick={() => void handleRevokeKey(k.id)}
                                  >
                                    Revoke
                                  </Button>
                                </div>
                              </PermissionGate>
                            ) : null}
                          </div>

                          {rotatingKeyId === k.id && canAdmin ? (
                            <div className="flex flex-wrap items-center gap-2 pt-1">
                              <Input
                                type="password"
                                autoComplete="off"
                                data-testid={`team-byok-key-rotate-input-${k.id}`}
                                value={rotateSecret}
                                onChange={(e) => setRotateSecret(e.target.value)}
                                placeholder="Enter replacement Team API key"
                                style={OVAL_INPUT_STYLE}
                              />
                              <Button
                                size="sm"
                                data-testid={`team-byok-key-rotate-save-${k.id}`}
                                disabled={!online || rotateKeyMut.isPending}
                                onClick={() => void handleRotateKey(k.id)}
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
            </>
          ) : null}
        </ScreenState>
      )}
    </section>
  );
}
