import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { Link } from '@tanstack/react-router';
import { useAuth, useOnlineStatus, usePermissions } from '../../app/auth';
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
import {
  TeamPermissionsOrgRequiredError,
  useCreateTeamMcpServerMutation,
  useDeleteTeamIntegrationMutation,
  useDeleteTeamMcpServerMutation,
  useDeleteTeamPluginMutation,
  useDeleteTeamSkillMutation,
  useTeamPermissionsQuery,
  useUpdateTeamMcpServerMutation,
  useUpdateTeamPermissionsMutation,
  useUpsertTeamIntegrationMutation,
  useUpsertTeamPluginMutation,
  useUpsertTeamSkillMutation,
} from './queries';

const SELECT_STYLE = {
  borderRadius: 'var(--hugo-radius-md)',
  borderColor: 'var(--hugo-fill-border-strong)',
  backgroundColor: 'var(--hugo-fill-input)',
  color: 'var(--hugo-ink-primary)',
  paddingInline: '14px',
  paddingBlock: '8px',
  minHeight: '38px',
} as const;

const PILL_BADGE_STYLE = {
  paddingInline: '12px',
  paddingBlock: '4px',
} as const;

const BUTTON_PAD_STYLE = {
  paddingInline: '16px',
  paddingBlock: '8px',
} as const;

/**
 * S57 — Team / Org Permissions Governance (`/portal/permissions`).
 * Implements CR-036 deliverables 1a/1b, 2, 3, 4, 5, 6, 7, and 8.
 */
export function TeamPermissionsRoute() {
  const auth = useAuth();
  const perms = usePermissions();
  const online = useOnlineStatus();

  const accountId = auth.user?.accountId ?? '';
  const permissionsLoaded = perms.permissionsLoaded;
  const canRead = permissionsLoaded && perms.hasPermission('team_permissions', 'read');
  const canAdmin = permissionsLoaded && perms.hasPermission('team_permissions', 'admin');

  const query = useTeamPermissionsQuery(accountId, canRead && online);
  const updateMut = useUpdateTeamPermissionsMutation(accountId);
  const createMcpMut = useCreateTeamMcpServerMutation(accountId);
  const updateMcpMut = useUpdateTeamMcpServerMutation(accountId);
  const deleteMcpMut = useDeleteTeamMcpServerMutation(accountId);
  const upsertIntegMut = useUpsertTeamIntegrationMutation(accountId);
  const deleteIntegMut = useDeleteTeamIntegrationMutation(accountId);
  const upsertSkillMut = useUpsertTeamSkillMutation(accountId);
  const deleteSkillMut = useDeleteTeamSkillMutation(accountId);
  const upsertPluginMut = useUpsertTeamPluginMutation(accountId);
  const deletePluginMut = useDeleteTeamPluginMutation(accountId);

  const cfg = query.data;

  // Draft toggles & lists synchronized from server config.
  const [allowPersonalMcp, setAllowPersonalMcp] = useState(true);
  const [mcpAllowlist, setMcpAllowlist] = useState<string[]>([]);
  const [allowlistDraft, setAllowlistDraft] = useState('');
  const [allowPersonalIntegrations, setAllowPersonalIntegrations] = useState(true);
  const [allowPersonalSkills, setAllowPersonalSkills] = useState(true);
  const [allowPersonalPlugins, setAllowPersonalPlugins] = useState(true);
  const [allowPersonalByok, setAllowPersonalByok] = useState(true);
  const [cloudInferenceEnabled, setCloudInferenceEnabled] = useState(true);
  const [allowedModels, setAllowedModels] = useState<string[]>([]);
  const [dirty, setDirty] = useState(false);
  const [initializedAccountId, setInitializedAccountId] = useState<string | null>(null);

  // Add Team MCP Server form.
  const [mcpName, setMcpName] = useState('');
  const [mcpDisplayName, setMcpDisplayName] = useState('');
  const [mcpUrl, setMcpUrl] = useState('');
  const [mcpTransport, setMcpTransport] = useState<'streamable_http' | 'sse' | 'stdio'>(
    'streamable_http',
  );
  const [mcpAuthType, setMcpAuthType] = useState<'oauth' | 'bearer' | 'header'>('oauth');
  const [mcpScopes, setMcpScopes] = useState('');
  const [mcpDescription, setMcpDescription] = useState('');

  // Add Team Integration form.
  const [integKey, setIntegKey] = useState('');
  const [integDisplayName, setIntegDisplayName] = useState('');
  const [integCategory, setIntegCategory] = useState('general');
  const [integAuthMode, setIntegAuthMode] = useState<'per_member_oauth' | 'org_app' | 'webhook'>(
    'per_member_oauth',
  );

  // Add Team Skill form.
  const [skillKey, setSkillKey] = useState('');
  const [skillDisplayName, setSkillDisplayName] = useState('');
  const [skillDescription, setSkillDescription] = useState('');

  // Add Team Plugin form.
  const [pluginName, setPluginName] = useState('');
  const [pluginDisplayName, setPluginDisplayName] = useState('');
  const [pluginVersion, setPluginVersion] = useState('');
  const [pluginDescription, setPluginDescription] = useState('');

  const [banner, setBanner] = useState<{ tone: StatusTone; text: string } | null>(null);

  useEffect(() => {
    if (!cfg) return;
    if (dirty && initializedAccountId === cfg.account_id) return;
    setAllowPersonalMcp(cfg.allow_personal_mcp);
    setMcpAllowlist([...(cfg.mcp_allowlist ?? [])]);
    setAllowPersonalIntegrations(cfg.allow_personal_integrations);
    setAllowPersonalSkills(cfg.allow_personal_skills);
    setAllowPersonalPlugins(cfg.allow_personal_plugins);
    setAllowPersonalByok(cfg.allow_personal_byok);
    setCloudInferenceEnabled(cfg.cloud_inference_enabled);
    setAllowedModels([...(cfg.allowed_models ?? [])]);
    setInitializedAccountId(cfg.account_id);
    setDirty(false);
  }, [cfg, dirty, initializedAccountId]);

  const modelOptions = useMemo(() => {
    const set = new Set<string>();
    for (const m of cfg?.available_models ?? []) {
      const trimmed = m.trim();
      if (trimmed) set.add(trimmed);
    }
    for (const m of allowedModels) {
      const trimmed = m.trim();
      if (trimmed) set.add(trimmed);
    }
    return Array.from(set).sort();
  }, [cfg?.available_models, allowedModels]);

  const lifecycle: ScreenLifecycleState = useMemo(() => {
    if (!online) return 'offline';
    if (!permissionsLoaded) return 'loading';
    if (!canRead) return 'error';
    if (query.isPending) return 'loading';
    if (query.isError) return 'error';
    if (!cfg) return 'empty';
    return 'ready';
  }, [online, permissionsLoaded, canRead, query.isPending, query.isError, cfg]);

  const handleAddAllowlistPattern = () => {
    const trimmed = allowlistDraft.trim();
    if (!trimmed) {
      setBanner({ tone: 'warn', text: 'Enter an MCP server URL pattern or domain first.' });
      return;
    }
    if (mcpAllowlist.includes(trimmed)) {
      setBanner({ tone: 'info', text: `"${trimmed}" is already on the MCP Allow List.` });
      return;
    }
    setMcpAllowlist((prev) => [...prev, trimmed]);
    setAllowlistDraft('');
    setDirty(true);
    setBanner(null);
  };

  const handleRemoveAllowlistPattern = (idx: number) => {
    setMcpAllowlist((prev) => prev.filter((_, i) => i !== idx));
    setDirty(true);
  };

  const handleToggleAllowedModel = (model: string) => {
    setAllowedModels((prev) =>
      prev.includes(model) ? prev.filter((item) => item !== model) : [...prev, model],
    );
    setDirty(true);
  };

  const handleSavePolicy = async () => {
    if (!canAdmin) return;
    setBanner(null);
    try {
      await updateMut.mutateAsync({
        allow_personal_mcp: allowPersonalMcp,
        mcp_allowlist: mcpAllowlist,
        allow_personal_integrations: allowPersonalIntegrations,
        allow_personal_skills: allowPersonalSkills,
        allow_personal_plugins: allowPersonalPlugins,
        allow_personal_byok: allowPersonalByok,
        cloud_inference_enabled: cloudInferenceEnabled,
        allowed_models: allowedModels,
      });
      setDirty(false);
      setBanner({
        tone: 'ok',
        text: 'Team / Org Permissions saved and enforced across member workspaces.',
      });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to save Team / Org Permissions.',
      });
    }
  };

  const handleCreateTeamMcp = async (e: FormEvent) => {
    e.preventDefault();
    if (!canAdmin) return;
    if (!mcpName.trim() || !mcpUrl.trim()) {
      setBanner({ tone: 'warn', text: 'Provide a server slug name and URL for the Team MCP server.' });
      return;
    }
    setBanner(null);
    const scopes = mcpScopes
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    try {
      await createMcpMut.mutateAsync({
        name: mcpName.trim(),
        display_name: mcpDisplayName.trim() || mcpName.trim(),
        description: mcpDescription.trim(),
        server_url: mcpUrl.trim(),
        transport: mcpTransport,
        auth_type: mcpAuthType,
        required_scopes: scopes,
        enabled: true,
      });
      setMcpName('');
      setMcpDisplayName('');
      setMcpUrl('');
      setMcpScopes('');
      setMcpDescription('');
      setBanner({
        tone: 'ok',
        text: 'Team-Enabled MCP server added with per-member authentication enforced.',
      });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to add Team-Enabled MCP server.',
      });
    }
  };

  const handleAddTeamIntegration = async (e: FormEvent) => {
    e.preventDefault();
    if (!canAdmin) return;
    if (!integKey.trim()) {
      setBanner({ tone: 'warn', text: 'Provide an integration key (for example: slack, linear).' });
      return;
    }
    setBanner(null);
    try {
      await upsertIntegMut.mutateAsync({
        integration_key: integKey.trim(),
        display_name: integDisplayName.trim() || integKey.trim(),
        category: integCategory.trim() || 'general',
        auth_mode: integAuthMode,
        enabled: true,
      });
      setIntegKey('');
      setIntegDisplayName('');
      setBanner({ tone: 'ok', text: 'Team-Enabled Integration saved.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to save Team Integration.',
      });
    }
  };

  const handleAddTeamSkill = async (e: FormEvent) => {
    e.preventDefault();
    if (!canAdmin) return;
    if (!skillKey.trim()) {
      setBanner({ tone: 'warn', text: 'Provide a skill identifier to share with Team members.' });
      return;
    }
    setBanner(null);
    try {
      await upsertSkillMut.mutateAsync({
        skill_key: skillKey.trim(),
        display_name: skillDisplayName.trim() || skillKey.trim(),
        description: skillDescription.trim(),
        enabled: true,
      });
      setSkillKey('');
      setSkillDisplayName('');
      setSkillDescription('');
      setBanner({ tone: 'ok', text: 'Team Skill shared with organization members.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to save Team Skill.',
      });
    }
  };

  const handleAddTeamPlugin = async (e: FormEvent) => {
    e.preventDefault();
    if (!canAdmin) return;
    if (!pluginName.trim()) {
      setBanner({ tone: 'warn', text: 'Provide a plugin package name to share with Team members.' });
      return;
    }
    setBanner(null);
    try {
      await upsertPluginMut.mutateAsync({
        plugin_name: pluginName.trim(),
        display_name: pluginDisplayName.trim() || pluginName.trim(),
        pinned_version: pluginVersion.trim(),
        description: pluginDescription.trim(),
        enabled: true,
      });
      setPluginName('');
      setPluginDisplayName('');
      setPluginVersion('');
      setPluginDescription('');
      setBanner({ tone: 'ok', text: 'Team Plugin added and shared with organization members.' });
    } catch (err) {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to save Team Plugin.',
      });
    }
  };

  const runRowAction = (action: () => Promise<unknown>, fallbackError: string) => {
    setBanner(null);
    void action().catch((err: unknown) => {
      setBanner({
        tone: 'error',
        text: err instanceof Error ? err.message : fallbackError,
      });
    });
  };

  if (query.error instanceof TeamPermissionsOrgRequiredError) {
    return (
      <section data-testid="screen-team-permissions" className="mx-auto max-w-5xl space-y-6">
        <Card>
          <CardHeader>
            <CardTitle>Team / Org Permissions</CardTitle>
            <CardDescription>
              Team Permissions governance is available only for Organization accounts.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <p
              data-testid="team-perm-org-required"
              className="text-sm"
              style={{ color: 'var(--hugo-ink-secondary)' }}
            >
              {query.error.message}
            </p>
          </CardContent>
        </Card>
      </section>
    );
  }

  return (
    <section
      data-testid="screen-team-permissions"
      data-screen-id="S57"
      className="mx-auto max-w-6xl space-y-6"
    >
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-2xl font-semibold tracking-tight">Team / Org Permissions</h1>
            {cfg && (
              <StatusPill
                tone="info"
                label={cfg.account_name || cfg.account_slug}
                style={PILL_BADGE_STYLE}
              />
            )}
            {cfg && (
              <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                <EntityLabel
                  id={cfg.account_id}
                  displayName={cfg.account_name || cfg.account_slug}
                  fallbackLabel="Organization"
                />
              </span>
            )}
          </div>
          <p className="text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Govern member capabilities across MCP servers, integrations, skills, plugins, allowed
            models, Personal BYOK, Cloud Inference, and workspace Settings menu visibility.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-3">
          {!canAdmin && permissionsLoaded && canRead && (
            <StatusPill
              tone="warn"
              label="Read-only"
              data-testid="team-perm-readonly-pill"
              style={PILL_BADGE_STYLE}
            />
          )}
          {canAdmin && (
            <Button
              type="button"
              variant="primary"
              data-testid="team-perm-save"
              disabled={updateMut.isPending || !cfg || !online}
              style={BUTTON_PAD_STYLE}
              onClick={() => void handleSavePolicy()}
            >
              {updateMut.isPending
                ? 'Saving...'
                : dirty
                  ? 'Save Permissions *'
                  : 'Save Permissions'}
            </Button>
          )}
        </div>
      </header>

      {banner && (
        <div
          role="status"
          data-testid="team-perm-banner"
          className="flex items-center justify-between gap-3 border px-4 py-3 text-sm"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border-strong)',
            backgroundColor: 'var(--hugo-surface-panel)',
          }}
        >
          <div className="flex items-center gap-2">
            <StatusPill
              tone={banner.tone}
              label={
                banner.tone === 'ok'
                  ? 'Saved'
                  : banner.tone === 'error'
                    ? 'Error'
                    : banner.tone === 'warn'
                      ? 'Notice'
                      : 'Info'
              }
              style={PILL_BADGE_STYLE}
            />
            <span>{banner.text}</span>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            style={{ paddingInline: '12px' }}
            onClick={() => setBanner(null)}
          >
            Dismiss
          </Button>
        </div>
      )}

      <ScreenState
        state={lifecycle}
        errorMessage={
          !canRead
            ? 'You do not have permission to view Team / Org Permissions.'
            : query.error instanceof Error
              ? query.error.message
              : 'Unable to load Team / Org Permissions.'
        }
        onRetry={() => void query.refetch()}
        retryTestId="team-perm-retry"
        emptyTitle="No permissions policy found"
        emptyDescription="Organization permissions could not be loaded for this account."
      >
        {cfg && (
          <div className="space-y-6">
            {/* 1a & 1b: Personal MCP Servers & MCP Allow List */}
            <Card data-testid="team-perm-section-personal-mcp">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <CardTitle>1. Personal MCP Servers &amp; Allow List</CardTitle>
                    <CardDescription>
                      Control whether Org members can register personal MCP servers and restrict
                      which server URLs or domains are permitted.
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone={allowPersonalMcp ? 'ok' : 'warn'}
                    label={allowPersonalMcp ? 'Personal MCP Enabled' : 'Personal MCP Disabled'}
                    style={PILL_BADGE_STYLE}
                  />
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                <label className="flex cursor-pointer items-center gap-3 text-sm font-medium">
                  <input
                    type="checkbox"
                    data-testid="team-perm-personal-mcp-toggle"
                    checked={allowPersonalMcp}
                    disabled={!canAdmin}
                    onChange={(e) => {
                      setAllowPersonalMcp(e.target.checked);
                      setDirty(true);
                    }}
                  />
                  <span>Enable Personal MCP Servers for organization members</span>
                </label>

                <div className="space-y-2.5 border-t pt-4" style={{ borderColor: 'var(--hugo-fill-border)' }}>
                  <div>
                    <div className="text-sm font-medium">Personal MCP Allow List</div>
                    <p className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                      When non-empty, members may only add personal MCP servers whose URL or host
                      matches one of these patterns (e.g.{' '}
                      <code>https://mcp.linear.app/*</code>, <code>*.acme.internal</code>). Leave
                      empty to allow any safe URL when Personal MCP is enabled.
                    </p>
                  </div>

                  {canAdmin && (
                    <div className="flex flex-wrap items-center gap-2">
                      <Input
                        data-testid="team-perm-mcp-allowlist-input"
                        placeholder="https://mcp.example.com/* or *.acme.internal"
                        value={allowlistDraft}
                        onChange={(e) => setAllowlistDraft(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') {
                            e.preventDefault();
                            handleAddAllowlistPattern();
                          }
                        }}
                        className="min-w-[280px] flex-1"
                      />
                      <Button
                        type="button"
                        variant="outline"
                        data-testid="team-perm-mcp-allowlist-add"
                        style={BUTTON_PAD_STYLE}
                        onClick={handleAddAllowlistPattern}
                      >
                        Add Pattern
                      </Button>
                    </div>
                  )}

                  {mcpAllowlist.length === 0 ? (
                    <p
                      data-testid="team-perm-mcp-allowlist-empty"
                      className="text-xs"
                      style={{ color: 'var(--hugo-ink-muted)' }}
                    >
                      No allow-list restrictions configured — any non-private HTTPS MCP URL is
                      allowed when Personal MCP is enabled.
                    </p>
                  ) : (
                    <ul
                      data-testid="team-perm-mcp-allowlist-list"
                      className="m-0 flex list-none flex-wrap gap-2 p-0"
                    >
                      {mcpAllowlist.map((pattern, index) => (
                        <li
                          key={`${pattern}-${index}`}
                          className="inline-flex items-center gap-2 border text-xs"
                          style={{
                            borderRadius: '9999px',
                            borderColor: 'var(--hugo-fill-border-strong)',
                            backgroundColor: 'var(--hugo-surface-panel)',
                            paddingInline: '12px',
                            paddingBlock: '5px',
                          }}
                        >
                          <code className="font-mono">{pattern}</code>
                          {canAdmin && (
                            <button
                              type="button"
                              data-testid={`team-perm-mcp-allowlist-remove-${index}`}
                              aria-label={`Remove ${pattern}`}
                              className="cursor-pointer border-0 bg-transparent text-xs font-semibold"
                              style={{
                                color: 'var(--hugo-ink-secondary)',
                                paddingInline: '6px',
                              }}
                              onClick={() => handleRemoveAllowlistPattern(index)}
                            >
                              Remove
                            </button>
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              </CardContent>
            </Card>

            {/* 2: Team-Enabled MCP Servers (Mandatory Per-Member Auth) */}
            <Card data-testid="team-perm-section-team-mcp">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <CardTitle>2. Team-Enabled MCP Servers</CardTitle>
                    <CardDescription>
                      Maintain connected MCP servers shared across all Org members. Every member
                      authenticates with their own individual credentials so upstream permissions are
                      strictly per-user — admin tokens are never shared.
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone="ok"
                    label="Per-Member Auth Enforced"
                    data-testid="team-perm-mcp-per-member-badge"
                    style={PILL_BADGE_STYLE}
                  />
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                {(cfg.team_mcp_servers ?? []).length === 0 ? (
                  <p className="text-sm" style={{ color: 'var(--hugo-ink-muted)' }}>
                    No Team-Enabled MCP servers configured yet.
                  </p>
                ) : (
                  <div className="space-y-2.5">
                    {(cfg.team_mcp_servers ?? []).map((srv) => (
                      <div
                        key={srv.id}
                        data-testid={`team-perm-mcp-row-${srv.id}`}
                        className="flex flex-wrap items-center justify-between gap-3 border p-3.5"
                        style={{
                          borderRadius: 'var(--hugo-radius-md)',
                          borderColor: 'var(--hugo-fill-border)',
                          backgroundColor: 'var(--hugo-surface-panel)',
                        }}
                      >
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-semibold">
                              <EntityLabel
                                id={srv.id}
                                displayName={srv.display_name || srv.name}
                                fallbackLabel="MCP Server"
                              />
                            </span>
                            <StatusPill
                              tone={srv.enabled ? 'ok' : 'warn'}
                              label={srv.enabled ? 'Enabled' : 'Disabled'}
                              style={PILL_BADGE_STYLE}
                            />
                            <StatusPill
                              tone="info"
                              label={`Own Auth (${srv.auth_type})`}
                              style={PILL_BADGE_STYLE}
                            />
                            <StatusPill
                              tone="idle"
                              label={`${srv.connected_member_count} connected`}
                              style={PILL_BADGE_STYLE}
                            />
                          </div>
                          <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                            <code className="font-mono">{srv.server_url}</code> · {srv.transport}
                            {srv.required_scopes.length > 0
                              ? ` · Scopes: ${srv.required_scopes.join(', ')}`
                              : ''}
                          </div>
                          {srv.description && (
                            <p className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                              {srv.description}
                            </p>
                          )}
                        </div>
                        {canAdmin && (
                          <div className="flex flex-wrap items-center gap-2">
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              data-testid={`team-perm-mcp-toggle-${srv.id}`}
                              disabled={updateMcpMut.isPending}
                              style={BUTTON_PAD_STYLE}
                              onClick={() =>
                                runRowAction(
                                  () =>
                                    updateMcpMut.mutateAsync({
                                      serverId: srv.id,
                                      body: { enabled: !srv.enabled },
                                    }),
                                  'Unable to update Team MCP server.',
                                )
                              }
                            >
                              {srv.enabled ? 'Disable' : 'Enable'}
                            </Button>
                            <Button
                              type="button"
                              variant="ghost"
                              size="sm"
                              data-testid={`team-perm-mcp-delete-${srv.id}`}
                              disabled={deleteMcpMut.isPending}
                              style={BUTTON_PAD_STYLE}
                              onClick={() =>
                                runRowAction(
                                  () => deleteMcpMut.mutateAsync(srv.id),
                                  'Unable to remove Team MCP server.',
                                )
                              }
                            >
                              Remove
                            </Button>
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                )}

                {canAdmin && (
                  <form
                    onSubmit={(e) => void handleCreateTeamMcp(e)}
                    className="grid gap-3 border-t pt-4 md:grid-cols-2"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <Input
                      data-testid="team-perm-mcp-name-input"
                      placeholder="Slug name (e.g. team-jira)"
                      value={mcpName}
                      onChange={(e) => setMcpName(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-mcp-display-input"
                      placeholder="Display name (e.g. Acme Jira MCP)"
                      value={mcpDisplayName}
                      onChange={(e) => setMcpDisplayName(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-mcp-url-input"
                      placeholder="Server URL (https://mcp.atlassian.com/v1)"
                      value={mcpUrl}
                      onChange={(e) => setMcpUrl(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-mcp-scopes-input"
                      placeholder="Required scopes (comma-separated, e.g. read, write)"
                      value={mcpScopes}
                      onChange={(e) => setMcpScopes(e.target.value)}
                    />
                    <select
                      aria-label="MCP transport"
                      data-testid="team-perm-mcp-transport-select"
                      value={mcpTransport}
                      onChange={(e) =>
                        setMcpTransport(e.target.value as 'streamable_http' | 'sse' | 'stdio')
                      }
                      className="border text-sm"
                      style={SELECT_STYLE}
                    >
                      <option value="streamable_http">Streamable HTTP</option>
                      <option value="sse">Server-Sent Events (SSE)</option>
                      <option value="stdio">Standard I/O (stdio)</option>
                    </select>
                    <select
                      aria-label="Per-member authentication type"
                      data-testid="team-perm-mcp-auth-select"
                      value={mcpAuthType}
                      onChange={(e) =>
                        setMcpAuthType(e.target.value as 'oauth' | 'bearer' | 'header')
                      }
                      className="border text-sm"
                      style={SELECT_STYLE}
                    >
                      <option value="oauth">Per-Member OAuth 2.1</option>
                      <option value="bearer">Per-Member Bearer Token</option>
                      <option value="header">Per-Member Custom Header</option>
                    </select>
                    <Input
                      data-testid="team-perm-mcp-description-input"
                      placeholder="Description shown to Org members (optional)"
                      value={mcpDescription}
                      onChange={(e) => setMcpDescription(e.target.value)}
                      className="md:col-span-2"
                    />
                    <div className="md:col-span-2">
                      <Button
                        type="submit"
                        variant="outline"
                        data-testid="team-perm-mcp-add"
                        disabled={createMcpMut.isPending}
                        style={BUTTON_PAD_STYLE}
                      >
                        {createMcpMut.isPending ? 'Adding...' : 'Add Team MCP Server'}
                      </Button>
                    </div>
                  </form>
                )}
              </CardContent>
            </Card>

            {/* 3: Integrations */}
            <Card data-testid="team-perm-section-integrations">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <CardTitle>3. Integrations</CardTitle>
                    <CardDescription>
                      Manage Team-Enabled Integrations shared with Org members and decide whether
                      members may also connect Personal Integrations.
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone={allowPersonalIntegrations ? 'ok' : 'warn'}
                    label={
                      allowPersonalIntegrations
                        ? 'Personal Integrations Allowed'
                        : 'Team Integrations Only'
                    }
                    style={PILL_BADGE_STYLE}
                  />
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                <label className="flex cursor-pointer items-center gap-3 text-sm font-medium">
                  <input
                    type="checkbox"
                    data-testid="team-perm-personal-integrations-toggle"
                    checked={allowPersonalIntegrations}
                    disabled={!canAdmin}
                    onChange={(e) => {
                      setAllowPersonalIntegrations(e.target.checked);
                      setDirty(true);
                    }}
                  />
                  <span>Allow Personal Integrations for organization members</span>
                </label>

                <div className="space-y-2">
                  {(cfg.team_integrations ?? []).map((item) => (
                    <div
                      key={item.id}
                      data-testid={`team-perm-integration-row-${item.id}`}
                      className="flex flex-wrap items-center justify-between gap-3 border p-3"
                      style={{
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border)',
                        backgroundColor: 'var(--hugo-surface-panel)',
                      }}
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-semibold">
                          <EntityLabel
                            id={item.id}
                            displayName={item.display_name || item.integration_key}
                            fallbackLabel="Integration"
                          />
                        </span>
                        <StatusPill
                          tone={item.enabled ? 'ok' : 'warn'}
                          label={item.enabled ? 'Enabled' : 'Disabled'}
                          style={PILL_BADGE_STYLE}
                        />
                        <StatusPill
                          tone="idle"
                          label={item.auth_mode}
                          style={PILL_BADGE_STYLE}
                        />
                        <span className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                          {item.category}
                        </span>
                      </div>
                      {canAdmin && (
                        <div className="flex items-center gap-2">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            data-testid={`team-perm-integration-toggle-${item.id}`}
                            style={BUTTON_PAD_STYLE}
                            onClick={() =>
                              runRowAction(
                                () =>
                                  upsertIntegMut.mutateAsync({
                                    integration_key: item.integration_key,
                                    display_name: item.display_name,
                                    category: item.category,
                                    description: item.description,
                                    auth_mode: item.auth_mode,
                                    enabled: !item.enabled,
                                  }),
                                'Unable to update Team integration.',
                              )
                            }
                          >
                            {item.enabled ? 'Disable' : 'Enable'}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            data-testid={`team-perm-integration-delete-${item.id}`}
                            style={BUTTON_PAD_STYLE}
                            onClick={() =>
                              runRowAction(
                                () => deleteIntegMut.mutateAsync(item.id),
                                'Unable to remove Team integration.',
                              )
                            }
                          >
                            Remove
                          </Button>
                        </div>
                      )}
                    </div>
                  ))}
                </div>

                {canAdmin && (
                  <form
                    onSubmit={(e) => void handleAddTeamIntegration(e)}
                    className="grid gap-3 border-t pt-4 md:grid-cols-4"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <Input
                      data-testid="team-perm-integration-key-input"
                      placeholder="Key (e.g. notion)"
                      value={integKey}
                      onChange={(e) => setIntegKey(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-integration-display-input"
                      placeholder="Display name (e.g. Notion)"
                      value={integDisplayName}
                      onChange={(e) => setIntegDisplayName(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-integration-category-input"
                      placeholder="Category (e.g. docs)"
                      value={integCategory}
                      onChange={(e) => setIntegCategory(e.target.value)}
                    />
                    <select
                      aria-label="Integration auth mode"
                      data-testid="team-perm-integration-auth-select"
                      value={integAuthMode}
                      onChange={(e) =>
                        setIntegAuthMode(
                          e.target.value as 'per_member_oauth' | 'org_app' | 'webhook',
                        )
                      }
                      className="border text-sm"
                      style={SELECT_STYLE}
                    >
                      <option value="per_member_oauth">Per-Member OAuth</option>
                      <option value="org_app">Org App</option>
                      <option value="webhook">Webhook</option>
                    </select>
                    <div className="md:col-span-4">
                      <Button
                        type="submit"
                        variant="outline"
                        data-testid="team-perm-integration-add"
                        disabled={upsertIntegMut.isPending}
                        style={BUTTON_PAD_STYLE}
                      >
                        Add Team Integration
                      </Button>
                    </div>
                  </form>
                )}
              </CardContent>
            </Card>

            {/* 4: Skills */}
            <Card data-testid="team-perm-section-skills">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <CardTitle>4. Skills</CardTitle>
                    <CardDescription>
                      Curate Team Skills shared with Org members and toggle whether members may
                      create or import Personal Skills.
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone={allowPersonalSkills ? 'ok' : 'warn'}
                    label={allowPersonalSkills ? 'Personal Skills Allowed' : 'Team Skills Only'}
                    style={PILL_BADGE_STYLE}
                  />
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                <label className="flex cursor-pointer items-center gap-3 text-sm font-medium">
                  <input
                    type="checkbox"
                    data-testid="team-perm-personal-skills-toggle"
                    checked={allowPersonalSkills}
                    disabled={!canAdmin}
                    onChange={(e) => {
                      setAllowPersonalSkills(e.target.checked);
                      setDirty(true);
                    }}
                  />
                  <span>Enable Personal Skills for organization members</span>
                </label>

                <div className="space-y-2">
                  {(cfg.team_skills ?? []).map((skill) => (
                    <div
                      key={skill.id}
                      data-testid={`team-perm-skill-row-${skill.id}`}
                      className="flex flex-wrap items-center justify-between gap-3 border p-3"
                      style={{
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border)',
                        backgroundColor: 'var(--hugo-surface-panel)',
                      }}
                    >
                      <div className="space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-sm font-semibold">
                            <EntityLabel
                              id={skill.id}
                              displayName={skill.display_name || skill.skill_key}
                              fallbackLabel="Skill"
                            />
                          </span>
                          <StatusPill
                            tone={skill.enabled ? 'ok' : 'warn'}
                            label={skill.enabled ? 'Shared' : 'Disabled'}
                            style={PILL_BADGE_STYLE}
                          />
                        </div>
                        {skill.description && (
                          <p className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                            {skill.description}
                          </p>
                        )}
                      </div>
                      {canAdmin && (
                        <div className="flex items-center gap-2">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            data-testid={`team-perm-skill-toggle-${skill.id}`}
                            style={BUTTON_PAD_STYLE}
                            onClick={() =>
                              runRowAction(
                                () =>
                                  upsertSkillMut.mutateAsync({
                                    skill_key: skill.skill_key,
                                    display_name: skill.display_name,
                                    description: skill.description,
                                    enabled: !skill.enabled,
                                  }),
                                'Unable to update Team skill.',
                              )
                            }
                          >
                            {skill.enabled ? 'Disable' : 'Enable'}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            data-testid={`team-perm-skill-delete-${skill.id}`}
                            style={BUTTON_PAD_STYLE}
                            onClick={() =>
                              runRowAction(
                                () => deleteSkillMut.mutateAsync(skill.id),
                                'Unable to remove Team skill.',
                              )
                            }
                          >
                            Remove
                          </Button>
                        </div>
                      )}
                    </div>
                  ))}
                </div>

                {canAdmin && (
                  <form
                    onSubmit={(e) => void handleAddTeamSkill(e)}
                    className="grid gap-3 border-t pt-4 md:grid-cols-3"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <Input
                      data-testid="team-perm-skill-key-input"
                      placeholder="Skill key (e.g. incident-postmortem)"
                      value={skillKey}
                      onChange={(e) => setSkillKey(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-skill-display-input"
                      placeholder="Display name"
                      value={skillDisplayName}
                      onChange={(e) => setSkillDisplayName(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-skill-description-input"
                      placeholder="Short description (optional)"
                      value={skillDescription}
                      onChange={(e) => setSkillDescription(e.target.value)}
                    />
                    <div className="md:col-span-3">
                      <Button
                        type="submit"
                        variant="outline"
                        data-testid="team-perm-skill-add"
                        disabled={upsertSkillMut.isPending}
                        style={BUTTON_PAD_STYLE}
                      >
                        Share Team Skill
                      </Button>
                    </div>
                  </form>
                )}
              </CardContent>
            </Card>

            {/* 5: Plugins */}
            <Card data-testid="team-perm-section-plugins">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <CardTitle>5. Plugins</CardTitle>
                    <CardDescription>
                      Share approved Team Plugins with Org members and control whether members may
                      install Personal Plugins.
                    </CardDescription>
                  </div>
                  <StatusPill
                    tone={allowPersonalPlugins ? 'ok' : 'warn'}
                    label={allowPersonalPlugins ? 'Personal Plugins Allowed' : 'Team Plugins Only'}
                    style={PILL_BADGE_STYLE}
                  />
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                <label className="flex cursor-pointer items-center gap-3 text-sm font-medium">
                  <input
                    type="checkbox"
                    data-testid="team-perm-personal-plugins-toggle"
                    checked={allowPersonalPlugins}
                    disabled={!canAdmin}
                    onChange={(e) => {
                      setAllowPersonalPlugins(e.target.checked);
                      setDirty(true);
                    }}
                  />
                  <span>Enable Personal Plugins for organization members</span>
                </label>

                <div className="space-y-2">
                  {(cfg.team_plugins ?? []).map((plugin) => (
                    <div
                      key={plugin.id}
                      data-testid={`team-perm-plugin-row-${plugin.id}`}
                      className="flex flex-wrap items-center justify-between gap-3 border p-3"
                      style={{
                        borderRadius: 'var(--hugo-radius-md)',
                        borderColor: 'var(--hugo-fill-border)',
                        backgroundColor: 'var(--hugo-surface-panel)',
                      }}
                    >
                      <div className="space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-sm font-semibold">
                            <EntityLabel
                              id={plugin.id}
                              displayName={plugin.display_name || plugin.plugin_name}
                              fallbackLabel="Plugin"
                            />
                          </span>
                          <StatusPill
                            tone={plugin.enabled ? 'ok' : 'warn'}
                            label={plugin.enabled ? 'Shared' : 'Disabled'}
                            style={PILL_BADGE_STYLE}
                          />
                          {plugin.pinned_version && (
                            <StatusPill
                              tone="idle"
                              label={`v${plugin.pinned_version}`}
                              style={PILL_BADGE_STYLE}
                            />
                          )}
                        </div>
                        {plugin.description && (
                          <p className="text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                            {plugin.description}
                          </p>
                        )}
                      </div>
                      {canAdmin && (
                        <div className="flex items-center gap-2">
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            data-testid={`team-perm-plugin-toggle-${plugin.id}`}
                            style={BUTTON_PAD_STYLE}
                            onClick={() =>
                              runRowAction(
                                () =>
                                  upsertPluginMut.mutateAsync({
                                    plugin_name: plugin.plugin_name,
                                    display_name: plugin.display_name,
                                    pinned_version: plugin.pinned_version,
                                    description: plugin.description,
                                    enabled: !plugin.enabled,
                                  }),
                                'Unable to update Team plugin.',
                              )
                            }
                          >
                            {plugin.enabled ? 'Disable' : 'Enable'}
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            data-testid={`team-perm-plugin-delete-${plugin.id}`}
                            style={BUTTON_PAD_STYLE}
                            onClick={() =>
                              runRowAction(
                                () => deletePluginMut.mutateAsync(plugin.id),
                                'Unable to remove Team plugin.',
                              )
                            }
                          >
                            Remove
                          </Button>
                        </div>
                      )}
                    </div>
                  ))}
                </div>

                {canAdmin && (
                  <form
                    onSubmit={(e) => void handleAddTeamPlugin(e)}
                    className="grid gap-3 border-t pt-4 md:grid-cols-4"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <Input
                      data-testid="team-perm-plugin-name-input"
                      placeholder="Plugin name (e.g. acme-jira)"
                      value={pluginName}
                      onChange={(e) => setPluginName(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-plugin-display-input"
                      placeholder="Display name"
                      value={pluginDisplayName}
                      onChange={(e) => setPluginDisplayName(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-plugin-version-input"
                      placeholder="Pinned version (e.g. 1.2.0)"
                      value={pluginVersion}
                      onChange={(e) => setPluginVersion(e.target.value)}
                    />
                    <Input
                      data-testid="team-perm-plugin-description-input"
                      placeholder="Description (optional)"
                      value={pluginDescription}
                      onChange={(e) => setPluginDescription(e.target.value)}
                    />
                    <div className="md:col-span-4">
                      <Button
                        type="submit"
                        variant="outline"
                        data-testid="team-perm-plugin-add"
                        disabled={upsertPluginMut.isPending}
                        style={BUTTON_PAD_STYLE}
                      >
                        Share Team Plugin
                      </Button>
                    </div>
                  </form>
                )}
              </CardContent>
            </Card>

            {/* 6: Models, Personal BYOK & Cloud Inference */}
            <Card data-testid="team-perm-section-models">
              <CardHeader>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <CardTitle>6. Allowed Models, Personal BYOK &amp; Cloud Inference</CardTitle>
                    <CardDescription>
                      Configure which models Org members may use, whether members can attach
                      Personal Models &amp; BYOK keys, and whether Cloud Inference is enabled
                      (synchronized with Team Inference &amp; BYOK).
                    </CardDescription>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <StatusPill
                      tone={allowPersonalByok ? 'ok' : 'warn'}
                      label={allowPersonalByok ? 'Personal BYOK Allowed' : 'Personal BYOK Disabled'}
                      style={PILL_BADGE_STYLE}
                    />
                    <StatusPill
                      tone={cloudInferenceEnabled ? 'ok' : 'warn'}
                      label={
                        cloudInferenceEnabled
                          ? 'Cloud Inference Enabled'
                          : 'Cloud Inference Disabled'
                      }
                      style={PILL_BADGE_STYLE}
                    />
                  </div>
                </div>
              </CardHeader>
              <CardContent className="space-y-4">
                <div className="grid gap-3 md:grid-cols-2">
                  <label className="flex cursor-pointer items-center gap-3 text-sm font-medium">
                    <input
                      type="checkbox"
                      data-testid="team-perm-personal-byok-toggle"
                      checked={allowPersonalByok}
                      disabled={!canAdmin}
                      onChange={(e) => {
                        setAllowPersonalByok(e.target.checked);
                        setDirty(true);
                      }}
                    />
                    <span>Allow Personal Models &amp; BYOK keys for members</span>
                  </label>

                  <label className="flex cursor-pointer items-center gap-3 text-sm font-medium">
                    <input
                      type="checkbox"
                      data-testid="team-perm-cloud-inference-toggle"
                      checked={cloudInferenceEnabled}
                      disabled={!canAdmin}
                      onChange={(e) => {
                        setCloudInferenceEnabled(e.target.checked);
                        setDirty(true);
                      }}
                    />
                    <span>Enable HuGo Cloud Inference for organization members</span>
                  </label>
                </div>

                <div className="space-y-2 border-t pt-4" style={{ borderColor: 'var(--hugo-fill-border)' }}>
                  <div className="text-sm font-medium">
                    Allowed Models ({allowedModels.length} selected)
                  </div>
                  <p className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    Leave unchecked to allow all enabled catalog models, or select specific models
                    to restrict member workspaces.
                  </p>
                  <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                    {modelOptions.map((modelRef) => {
                      const checked = allowedModels.includes(modelRef);
                      return (
                        <label
                          key={modelRef}
                          className="flex cursor-pointer items-center gap-2.5 border text-xs font-medium"
                          style={{
                            borderRadius: 'var(--hugo-radius-sm)',
                            borderColor: checked
                              ? 'var(--hugo-accent-primary)'
                              : 'var(--hugo-fill-border)',
                            backgroundColor: 'var(--hugo-surface-panel)',
                            paddingInline: '12px',
                            paddingBlock: '8px',
                          }}
                        >
                          <input
                            type="checkbox"
                            data-testid={`team-perm-model-toggle-${modelRef}`}
                            checked={checked}
                            disabled={!canAdmin}
                            onChange={() => handleToggleAllowedModel(modelRef)}
                          />
                          <span className="truncate font-mono">{modelRef}</span>
                        </label>
                      );
                    })}
                  </div>
                </div>
              </CardContent>
            </Card>

            {/* 7 & 8: Prompts & Storage Policy Summary */}
            <div className="grid gap-4 md:grid-cols-2">
              <Card data-testid="team-perm-prompts-policy">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>7. Prompts Governance</CardTitle>
                    <StatusPill tone="info" label="Platform-Managed" style={PILL_BADGE_STYLE} />
                  </div>
                  <CardDescription>Maintained at the Platform layer.</CardDescription>
                </CardHeader>
                <CardContent>
                  <p className="text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    {cfg.prompts_policy?.summary}
                  </p>
                </CardContent>
              </Card>

              <Card data-testid="team-perm-storage-policy">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>8. Storage Management</CardTitle>
                    <StatusPill tone="info" label="Team / Org Portal" style={PILL_BADGE_STYLE} />
                  </div>
                  <CardDescription>Centralized for Org members.</CardDescription>
                </CardHeader>
                <CardContent className="space-y-3">
                  <p className="text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    {cfg.storage_policy?.summary}
                  </p>
                  <Link
                    to="/portal/storage"
                    data-testid="team-perm-open-portal-storage"
                    className="hugo-focus-ring hugo-transition inline-flex items-center border text-sm font-medium"
                    style={{
                      borderRadius: 'var(--hugo-radius-md)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-control)',
                      color: 'var(--hugo-ink-primary)',
                      paddingInline: '16px',
                      paddingBlock: '8px',
                    }}
                  >
                    Open Org Storage (/portal/storage)
                  </Link>
                </CardContent>
              </Card>
            </div>
          </div>
        )}
      </ScreenState>
    </section>
  );
}
