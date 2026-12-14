import { useMemo, useState } from 'react';
import { useRouter } from '@tanstack/react-router';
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
  type StatusTone,
} from '../../components/ui';
import { PermissionGate, useOnlineStatus, usePermissions } from '../../app/auth';
import {
  TeamMcpServersMemberSection,
  useCurrentWorkspaceCapabilities,
} from '../team-permissions/MemberGovernanceWidgets';
import {
  isMcpOfflineError,
  useCreateMcpServerMutation,
  useDeleteMcpServerMutation,
  useDomainPoliciesQuery,
  useMcpServersQuery,
  useMcpToolsQuery,
  useParseMcpPasteMutation,
  usePutDomainRoutingPolicyMutation,
  usePutMcpToolPolicyMutation,
  useStartMcpOAuthMutation,
  useTestMcpServerMutation,
  useUpdateMcpServerMutation,
  type McpOAuthStartResponse,
  type McpParseDraft,
  type McpServer,
  type McpTestResult,
  type McpTool,
} from './queries';

export interface McpServersRouteProps {
  /** Injectable callback for OAuth pop-out URL (defaults to opening a new tab). */
  onOpenAuthUrl?: (url: string) => void;
}

const TOOL_POLICIES: readonly McpTool['policy'][] = ['allow', 'ask', 'block'] as const;

function healthBadge(
  health: string | undefined,
  enabled: boolean | undefined,
): { tone: StatusTone; label: string } {
  if (enabled === false) {
    return { tone: 'idle', label: 'Disabled' };
  }
  switch ((health ?? 'unknown').toLowerCase()) {
    case 'healthy':
    case 'connected':
    case 'ok':
      return { tone: 'ok', label: 'Connected' };
    case 'auth_required':
      return { tone: 'warn', label: 'Auth required' };
    case 'unhealthy':
    case 'error':
    case 'failed':
      return { tone: 'error', label: 'Failed' };
    case 'disabled':
      return { tone: 'idle', label: 'Disabled' };
    default:
      return { tone: 'idle', label: health ?? 'Unknown' };
  }
}

function extractDomainFromServer(server: McpServer | null): string {
  if (!server?.url) return '';
  try {
    return new URL(server.url).hostname;
  } catch {
    return '';
  }
}

export function sanitizeHttpUrl(raw: string | undefined): string | null {
  if (!raw || !raw.trim()) return null;
  try {
    const parsed = new URL(raw.trim());
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') {
      return parsed.toString();
    }
    return null;
  } catch {
    return null;
  }
}

export function McpServersRoute({ onOpenAuthUrl }: McpServersRouteProps = {}) {
  const router = useRouter({ warn: false });
  const online = useOnlineStatus();
  const { hasPermission } = usePermissions();
  const canWrite = hasPermission('mcp_server', 'write');
  const canDomainPolicyRead = hasPermission('integration_policy', 'read');
  const canDomainPolicyAdmin = hasPermission('integration_policy', 'admin');
  const capabilities = useCurrentWorkspaceCapabilities();
  const personalMcpAllowed = capabilities ? capabilities.allow_personal_mcp : true;

  const [selectedServerId, setSelectedServerId] = useState<string>('');
  const [pasteInput, setPasteInput] = useState<string>('');
  const [parsedDraft, setParsedDraft] = useState<McpParseDraft | null>(null);
  const [draftName, setDraftName] = useState<string>('');
  const [draftUrl, setDraftUrl] = useState<string>('');
  const [draftCommand, setDraftCommand] = useState<string>('');
  const [draftTransport, setDraftTransport] = useState<string>('streamable-http');
  const [draftRunsOn, setDraftRunsOn] = useState<string>('cloud');

  const [testResultByServer, setTestResultByServer] = useState<Record<string, McpTestResult>>({});
  const [oauthBanner, setOauthBanner] = useState<McpOAuthStartResponse | null>(null);
  const [customDomain, setCustomDomain] = useState<string>('');

  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  const serversQuery = useMcpServersQuery();
  const servers = serversQuery.data ?? [];

  const effectiveServerId = useMemo(() => {
    if (selectedServerId && servers.some((s) => s.id === selectedServerId)) {
      return selectedServerId;
    }
    return servers[0]?.id ?? '';
  }, [selectedServerId, servers]);

  const activeServer = useMemo(
    () => servers.find((s) => s.id === effectiveServerId) ?? null,
    [servers, effectiveServerId],
  );

  const toolsQuery = useMcpToolsQuery(effectiveServerId || undefined);
  const domainPoliciesQuery = useDomainPoliciesQuery(canDomainPolicyRead);

  const parseMutation = useParseMcpPasteMutation();
  const createMutation = useCreateMcpServerMutation();
  const updateMutation = useUpdateMcpServerMutation();
  const deleteMutation = useDeleteMcpServerMutation();
  const testMutation = useTestMcpServerMutation();
  const toolPolicyMutation = usePutMcpToolPolicyMutation();
  const oauthMutation = useStartMcpOAuthMutation();
  const domainPolicyMutation = usePutDomainRoutingPolicyMutation();

  const tools = toolsQuery.data ?? [];
  const domainPolicies = domainPoliciesQuery.data ?? [];

  const serverDomain = useMemo(() => extractDomainFromServer(activeServer), [activeServer]);
  const derivedDomain = useMemo(
    () => customDomain.trim() || serverDomain,
    [customDomain, serverDomain],
  );

  const activeDomainPolicy = useMemo(
    () =>
      derivedDomain
        ? domainPolicies.find((p) => p.domain.toLowerCase() === derivedDomain.toLowerCase()) ?? null
        : null,
    [domainPolicies, derivedDomain],
  );

  const primaryError = serversQuery.error;
  let screenState: ScreenLifecycleState = 'ready';
  if (!online && servers.length === 0 && !serversQuery.data) {
    screenState = 'offline';
  } else if (serversQuery.isPending) {
    screenState = 'loading';
  } else if (primaryError) {
    screenState = isMcpOfflineError(primaryError) || !online ? 'offline' : 'error';
  } else if (servers.length === 0) {
    screenState = 'empty';
  }

  const handleParsePaste = async () => {
    setActionError(null);
    setActionNotice(null);
    if (!pasteInput.trim()) {
      setActionError('Paste an MCP URL, claude mcp add command, or JSON config first.');
      return;
    }
    try {
      const parsed = await parseMutation.mutateAsync(pasteInput.trim());
      const first = parsed.drafts[0];
      if (!first) {
        setActionError('No MCP server definitions found in pasted text.');
        return;
      }
      setParsedDraft(first);
      setDraftName(first.name ?? '');
      setDraftTransport(first.transport ?? 'streamable-http');
      setDraftUrl(first.url ?? '');
      setDraftCommand(first.command ?? '');
      setDraftRunsOn(first.runs_on ?? 'cloud');
      setActionNotice(
        `Parsed ${parsed.kind} config for "${first.name}". Review missing fields and save.`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to parse pasted MCP snippet.');
    }
  };

  const handleSaveParsedDraft = async () => {
    setActionError(null);
    setActionNotice(null);
    if (!draftName.trim()) {
      setActionError('Server name is required.');
      return;
    }
    try {
      const created = await createMutation.mutateAsync({
        name: draftName.trim(),
        transport: draftTransport,
        ...(draftUrl.trim() ? { url: draftUrl.trim() } : {}),
        ...(draftCommand.trim() ? { command: draftCommand.trim() } : {}),
        ...(parsedDraft?.args ? { args: parsedDraft.args } : {}),
        runs_on: draftRunsOn,
        scope: parsedDraft?.scope ?? 'account',
        enabled: true,
      });
      if (created.id) {
        setSelectedServerId(created.id);
      }
      setParsedDraft(null);
      setPasteInput('');
      setActionNotice(`Added MCP server "${created.name ?? draftName}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to add MCP server.');
    }
  };

  const handleTestServer = async (server: McpServer) => {
    if (!server.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      const res = await testMutation.mutateAsync(server.id);
      setTestResultByServer((prev) => ({ ...prev, [server.id!]: res }));
      if (res.ok) {
        setActionNotice(`Connected: ${res.tool_count ?? res.tools?.length ?? 0} tools`);
      } else {
        setActionError(`Failed: ${res.detail ?? res.health}`);
      }
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : 'Server probe failed.';
      setTestResultByServer((prev) => ({
        ...prev,
        [server.id!]: {
          server_id: server.id!,
          ok: false,
          health: 'unhealthy',
          detail: msg,
        },
      }));
      setActionError(`Failed: ${msg}`);
    }
  };

  const handleStartOAuth = async (server: McpServer) => {
    if (!server.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      const res = await oauthMutation.mutateAsync(server.id);
      const safeUrl = sanitizeHttpUrl(res.authorization_url);
      if (!safeUrl) {
        setOauthBanner(null);
        setActionError('Refused to open OAuth authorization URL with unsupported scheme.');
        return;
      }
      const sanitizedRes: McpOAuthStartResponse = {
        ...res,
        authorization_url: safeUrl,
      };
      setOauthBanner(sanitizedRes);
      if (onOpenAuthUrl) {
        onOpenAuthUrl(safeUrl);
      } else if (typeof window !== 'undefined' && typeof window.open === 'function') {
        try {
          window.open(safeUrl, '_blank', 'noopener,noreferrer');
        } catch {
          // Popup blocked; link remains visible in banner.
        }
      }
      setActionNotice(`OAuth sign-in started for "${server.name ?? server.id}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to start OAuth sign-in.');
    }
  };

  const handleToggleServer = async (server: McpServer) => {
    if (!server.id) return;
    setActionError(null);
    setActionNotice(null);
    const nextEnabled = server.enabled === false;
    try {
      await updateMutation.mutateAsync({
        serverId: server.id,
        body: {
          enabled: nextEnabled,
          ...(server.version !== undefined ? { base_version: server.version } : {}),
        },
      });
      setActionNotice(
        nextEnabled
          ? `Enabled MCP server "${server.name ?? server.id}".`
          : `Disabled MCP server "${server.name ?? server.id}".`,
      );
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to toggle MCP server.');
    }
  };

  const handleToolPolicyChange = async (toolName: string, policy: McpTool['policy']) => {
    if (!effectiveServerId) return;
    setActionError(null);
    setActionNotice(null);
    try {
      await toolPolicyMutation.mutateAsync({
        serverId: effectiveServerId,
        tool: toolName,
        policy,
      });
      setActionNotice(`Policy saved: ${toolName} → ${policy}`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to save tool policy.');
    }
  };

  const handleDenyForceBrowser = async () => {
    setActionError(null);
    setActionNotice(null);
    if (!derivedDomain) {
      setActionError('Enter a target domain before setting a force-browser override.');
      return;
    }
    try {
      const policy = await domainPolicyMutation.mutateAsync({
        domain: derivedDomain,
        routing_mode: 'force_browser',
        denied_connectors: ['mcp'],
        reason: 'Denied digital MCP connector; forced Browser MCP mode from S14.',
      });
      setActionNotice(`Browser MCP mode enabled for ${policy.domain} (MCP connector denied).`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to set force-browser policy.');
    }
  };

  const handleDeleteServer = async (server: McpServer) => {
    if (!server.id) return;
    setActionError(null);
    setActionNotice(null);
    try {
      await deleteMutation.mutateAsync(server.id);
      setActionNotice(`Removed MCP server "${server.name ?? server.id}".`);
    } catch (err: unknown) {
      setActionError(err instanceof Error ? err.message : 'Unable to delete MCP server.');
    }
  };

  const handleRetryAll = () => {
    setActionError(null);
    void serversQuery.refetch();
    if (effectiveServerId) {
      void toolsQuery.refetch();
    }
  };

  const activeTestResult = effectiveServerId ? testResultByServer[effectiveServerId] : undefined;

  return (
    <section data-testid="screen-mcp" className="space-y-4">
      <div data-testid="screen-mcp-servers" className="space-y-4">
        <header className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 className="m-0 text-xl font-semibold">MCP Servers</h1>
            <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Paste URL, CLI command, or JSON to add MCP servers, run live tests, sign in via OAuth, and enforce per-tool policies.
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <StatusPill tone={online ? 'ok' : 'warn'} label={online ? 'Online' : 'Offline'} />
            <a
              href="/integrations"
              data-testid="mcp-open-integrations-hub"
              onClick={(event) => {
                if (
                  event.defaultPrevented ||
                  event.button !== 0 ||
                  event.metaKey ||
                  event.ctrlKey ||
                  event.shiftKey ||
                  event.altKey
                ) {
                  return;
                }
                event.preventDefault();
                if (router) {
                  void router.navigate({ to: '/integrations' });
                } else if (
                  typeof window !== 'undefined' &&
                  typeof window.history?.pushState === 'function'
                ) {
                  window.history.pushState(null, '', '/integrations');
                  window.dispatchEvent(new PopStateEvent('popstate'));
                }
              }}
              className="hugo-focus-ring inline-flex items-center border px-3 py-1.5 text-sm font-medium no-underline"
              style={{
                backgroundColor: 'var(--hugo-fill-subtle)',
                borderColor: 'var(--hugo-fill-border-strong)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              Integrations Hub
            </a>
          </div>
        </header>

        <TeamMcpServersMemberSection />

        {/* Paste-anything box (gated by mcp_server:write) */}
        <PermissionGate require={{ obj: 'mcp_server', act: 'write' }}>
          <Card data-testid="mcp-paste-card">
            <CardHeader>
              <div>
                <CardTitle>Paste to add MCP server</CardTitle>
                <CardDescription>
                  Accepts an HTTPS endpoint URL, <code>claude mcp add …</code> command, or Claude Desktop / Cursor <code>mcpServers</code> JSON.
                </CardDescription>
              </div>
            </CardHeader>
            <CardContent className="space-y-3">
              <textarea
                aria-label="Paste MCP server URL, command, or JSON"
                data-testid="mcp-paste-input"
                rows={3}
                disabled={!personalMcpAllowed}
                placeholder='https://mcp.acme.test/v1 or {"mcpServers":{"crm":{"url":"https://mcp.acme.test/v1"}}}'
                value={pasteInput}
                onChange={(e) => setPasteInput(e.target.value)}
                className="hugo-focus-ring w-full border p-2.5 font-mono text-xs"
                style={{
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                  color: 'var(--hugo-ink-primary)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              />

              {parsedDraft && personalMcpAllowed && (
                <div
                  data-testid="mcp-parsed-form"
                  className="space-y-3 border p-3"
                  style={{
                    backgroundColor: 'var(--hugo-surface-panel)',
                    borderColor: 'var(--hugo-fill-border-strong)',
                    borderRadius: 'var(--hugo-radius-md)',
                  }}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <strong className="text-sm">Parsed configuration</strong>
                    <StatusPill tone="info" label={draftTransport} />
                  </div>

                  {parsedDraft.missing_fields && parsedDraft.missing_fields.length > 0 && (
                    <div
                      data-testid="mcp-missing-fields"
                      role="status"
                      className="border px-2.5 py-1.5 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-warn-surface)',
                        borderColor: 'var(--hugo-status-warn)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      Missing fields highlighted: {parsedDraft.missing_fields.join(', ')}
                    </div>
                  )}

                  {parsedDraft.warnings && parsedDraft.warnings.length > 0 && (
                    <ul className="m-0 list-disc pl-5 text-xs" style={{ color: 'var(--hugo-status-warn)' }}>
                      {parsedDraft.warnings.map((w) => (
                        <li key={w}>{w}</li>
                      ))}
                    </ul>
                  )}

                  <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
                    <label className="space-y-1 text-xs">
                      <span>Name</span>
                      <Input
                        data-testid="mcp-draft-name"
                        value={draftName}
                        onChange={(e) => setDraftName(e.target.value)}
                      />
                    </label>
                    <label className="space-y-1 text-xs">
                      <span>URL (HTTP/SSE)</span>
                      <Input
                        data-testid="mcp-draft-url"
                        value={draftUrl}
                        onChange={(e) => setDraftUrl(e.target.value)}
                      />
                    </label>
                    <label className="space-y-1 text-xs">
                      <span>Command (stdio)</span>
                      <Input
                        data-testid="mcp-draft-command"
                        value={draftCommand}
                        onChange={(e) => setDraftCommand(e.target.value)}
                      />
                    </label>
                  </div>

                  <div className="flex items-center gap-2">
                    <Button
                      size="sm"
                      variant="primary"
                      data-testid="mcp-draft-save"
                      disabled={!online || createMutation.isPending || !personalMcpAllowed}
                      onClick={() => void handleSaveParsedDraft()}
                    >
                      {createMutation.isPending ? 'Adding…' : 'Add MCP server'}
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setParsedDraft(null)}>
                      Clear draft
                    </Button>
                  </div>
                </div>
              )}
            </CardContent>
            <CardFooter>
              <Button
                variant="primary"
                data-testid="mcp-paste-add"
                disabled={!online || parseMutation.isPending || !personalMcpAllowed}
                onClick={() => void handleParsePaste()}
              >
                {!personalMcpAllowed
                  ? 'Disabled by Team Policy'
                  : parseMutation.isPending
                    ? 'Parsing…'
                    : 'Parse & add'}
              </Button>
            </CardFooter>
          </Card>
        </PermissionGate>

        {actionError !== null && (
          <div
            data-testid="mcp-action-error"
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
            data-testid="mcp-action-notice"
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

        {oauthBanner && sanitizeHttpUrl(oauthBanner.authorization_url) && (
          <div
            data-testid="mcp-signin-banner"
            role="status"
            className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--hugo-status-info-surface)',
              borderColor: 'var(--hugo-status-info)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            <div>
              <strong>OAuth authorization URL ready:</strong>{' '}
              <a
                href={sanitizeHttpUrl(oauthBanner.authorization_url)!}
                target="_blank"
                rel="noopener noreferrer"
                data-testid="mcp-oauth-link"
              >
                {sanitizeHttpUrl(oauthBanner.authorization_url)}
              </a>
            </div>
            <Button size="sm" variant="ghost" onClick={() => setOauthBanner(null)}>
              Dismiss
            </Button>
          </div>
        )}

        <ScreenState
          state={screenState}
          emptyTitle="No MCP servers configured"
          emptyDescription="Paste an MCP server URL, command, or JSON snippet above to connect tools."
          errorMessage={
            primaryError instanceof Error ? primaryError.message : 'Unable to load MCP servers.'
          }
          onRetry={handleRetryAll}
          retryTestId="mcp-retry"
        >
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
            {/* Server list */}
            <div className="space-y-3 lg:col-span-5" data-testid="mcp-servers-list">
              {servers.map((server) => {
                const isSelected = server.id === effectiveServerId;
                const badge = healthBadge(server.health, server.enabled);
                return (
                  <Card
                    key={server.id ?? server.name}
                    data-testid="mcp-server-card"
                    style={{
                      borderColor: isSelected
                        ? 'var(--hugo-identity-teal)'
                        : 'var(--hugo-fill-border)',
                    }}
                  >
                    <CardHeader>
                      <button
                        type="button"
                        onClick={() => {
                          if (server.id) setSelectedServerId(server.id);
                        }}
                        className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-left"
                      >
                        <CardTitle>{server.name ?? 'Unnamed server'}</CardTitle>
                        <CardDescription>
                          {server.transport ?? 'streamable-http'} · runs on{' '}
                          {server.runs_on ?? 'cloud'}
                        </CardDescription>
                      </button>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <StatusPill tone={badge.tone} label={badge.label} />
                        <StatusPill
                          tone={server.enabled === false ? 'idle' : 'ok'}
                          label={server.enabled === false ? 'Disabled' : 'Enabled'}
                        />
                      </div>
                    </CardHeader>

                    <CardContent className="space-y-1 text-xs">
                      {server.url && (
                        <div className="font-mono break-all" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          {server.url}
                        </div>
                      )}
                      {server.command && (
                        <div className="font-mono break-all" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          {server.command}
                        </div>
                      )}
                    </CardContent>

                    <CardFooter>
                      <PermissionGate require={{ obj: 'mcp_server', act: 'write' }}>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid={isSelected ? 'mcp-test' : `mcp-test-${server.id}`}
                          disabled={testMutation.isPending}
                          onClick={() => void handleTestServer(server)}
                        >
                          {testMutation.isPending ? 'Testing…' : 'Test'}
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid={isSelected ? 'mcp-signin' : `mcp-signin-${server.id}`}
                          disabled={oauthMutation.isPending}
                          onClick={() => void handleStartOAuth(server)}
                        >
                          Sign in
                        </Button>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid={isSelected ? 'mcp-toggle' : `mcp-toggle-${server.id}`}
                          disabled={updateMutation.isPending}
                          onClick={() => void handleToggleServer(server)}
                        >
                          {server.enabled === false ? 'Enable' : 'Disable'}
                        </Button>
                        <Button
                          size="sm"
                          variant="danger"
                          data-testid={`mcp-delete-${server.id}`}
                          disabled={deleteMutation.isPending}
                          onClick={() => void handleDeleteServer(server)}
                        >
                          Remove
                        </Button>
                      </PermissionGate>
                    </CardFooter>
                  </Card>
                );
              })}
            </div>

            {/* Selected server tools, test probe output & CR-009 domain force-browser override */}
            <div className="space-y-4 lg:col-span-7">
              {activeServer && (
                <>
                  {activeTestResult && (
                    <Card data-testid="mcp-test-result">
                      <CardHeader>
                        <CardTitle>Live probe result ({activeServer.name})</CardTitle>
                        <StatusPill
                          tone={activeTestResult.ok ? 'ok' : 'error'}
                          label={
                            activeTestResult.ok
                              ? `Connected: ${activeTestResult.tool_count ?? activeTestResult.tools?.length ?? 0} tools`
                              : `Failed: ${activeTestResult.detail ?? activeTestResult.health}`
                          }
                        />
                      </CardHeader>
                      {activeTestResult.latency_ms !== undefined && (
                        <CardContent className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                          Latency: {activeTestResult.latency_ms} ms
                        </CardContent>
                      )}
                    </Card>
                  )}

                  {/* Per-tool policy table */}
                  <Card data-testid="mcp-tools-card">
                    <CardHeader>
                      <div>
                        <CardTitle>
                          Tools on {activeServer.name} ({tools.length})
                        </CardTitle>
                        <CardDescription>
                          Set per-tool execution policy (allow, ask, or block) enforced before dispatch.
                        </CardDescription>
                      </div>
                    </CardHeader>
                    <CardContent>
                      {toolsQuery.isPending ? (
                        <ScreenState state="loading" />
                      ) : toolsQuery.error ? (
                        <ScreenState
                          state="error"
                          errorMessage={
                            toolsQuery.error instanceof Error
                              ? toolsQuery.error.message
                              : 'Unable to load MCP tools.'
                          }
                          onRetry={() => void toolsQuery.refetch()}
                        />
                      ) : tools.length === 0 ? (
                        <ScreenState
                          state="empty"
                          emptyTitle="No tools discovered yet"
                          emptyDescription="Run Test to discover tools exposed by this server."
                        />
                      ) : (
                        <ul className="m-0 list-none space-y-2 p-0" data-testid="mcp-tools-list">
                          {tools.map((tool, index) => (
                            <li
                              key={tool.name}
                              data-testid="mcp-tool-row"
                              className="flex flex-wrap items-center justify-between gap-2 border p-2.5 text-xs"
                              style={{
                                borderColor: 'var(--hugo-fill-border)',
                                backgroundColor: 'var(--hugo-surface-panel)',
                                borderRadius: 'var(--hugo-radius-sm)',
                              }}
                            >
                              <div className="space-y-0.5">
                                <div className="font-mono font-semibold">{tool.name}</div>
                                {tool.description && (
                                  <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                                    {tool.description}
                                  </div>
                                )}
                                <div className="flex flex-wrap gap-1 pt-0.5">
                                  {tool.read_only && <StatusPill tone="ok" label="Read-only" />}
                                  {tool.destructive && (
                                    <StatusPill tone="error" label="Destructive" />
                                  )}
                                </div>
                              </div>

                              <div className="flex items-center gap-2">
                                <StatusPill
                                  tone={
                                    tool.policy === 'allow'
                                      ? 'ok'
                                      : tool.policy === 'block'
                                        ? 'error'
                                        : 'warn'
                                  }
                                  label={tool.policy}
                                />
                                {canWrite && (
                                  <select
                                    aria-label={`Policy for tool ${tool.name}`}
                                    data-testid={
                                      index === 0
                                        ? 'mcp-tool-policy'
                                        : `mcp-tool-policy-${tool.name}`
                                    }
                                    value={tool.policy}
                                    disabled={toolPolicyMutation.isPending}
                                    onChange={(e) =>
                                      void handleToolPolicyChange(
                                        tool.name,
                                        e.target.value as McpTool['policy'],
                                      )
                                    }
                                    className="border px-2 py-1 text-xs"
                                    style={{
                                      backgroundColor: 'var(--hugo-fill-subtle)',
                                      borderColor: 'var(--hugo-fill-border-strong)',
                                      color: 'var(--hugo-ink-primary)',
                                      borderRadius: 'var(--hugo-radius-sm)',
                                    }}
                                  >
                                    {TOOL_POLICIES.map((p) => (
                                      <option key={p} value={p}>
                                        {p}
                                      </option>
                                    ))}
                                  </select>
                                )}
                              </div>
                            </li>
                          ))}
                        </ul>
                      )}
                    </CardContent>
                  </Card>

                  {/* CR-009 D-058: Deny digital MCP connector & Force Browser MCP (HTTP/SSE servers only) */}
                  {serverDomain && (
                  <Card data-testid="mcp-domain-routing-card">
                    <CardHeader>
                      <div>
                        <CardTitle>Connector Routing Override (Browser MCP fallback)</CardTitle>
                        <CardDescription>
                          Deny discovered MCP endpoints for a domain to force Browser MCP UI automation instead.
                        </CardDescription>
                      </div>
                      <StatusPill
                        tone={activeDomainPolicy?.routing_mode === 'force_browser' ? 'warn' : 'info'}
                        label={
                          activeDomainPolicy?.routing_mode === 'force_browser'
                            ? 'Force Browser'
                            : activeDomainPolicy?.routing_mode ?? 'digital_preferred'
                        }
                      />
                    </CardHeader>
                    <CardContent className="flex flex-wrap items-center gap-2">
                      <Input
                        aria-label="Target domain for force-browser override"
                        data-testid="mcp-domain-input"
                        disabled={!canDomainPolicyAdmin}
                        value={customDomain}
                        placeholder={derivedDomain || 'Enter domain (e.g. portal.acme.test)'}
                        onChange={(e) => setCustomDomain(e.target.value)}
                        className="flex-1 min-w-[200px]"
                      />
                      <PermissionGate require={{ obj: 'integration_policy', act: 'admin' }}>
                        <Button
                          size="sm"
                          variant="outline"
                          data-testid="mcp-deny-force-browser"
                          disabled={!derivedDomain || domainPolicyMutation.isPending}
                          onClick={() => void handleDenyForceBrowser()}
                        >
                          {domainPolicyMutation.isPending
                            ? 'Saving…'
                            : 'Deny MCP & Force Browser'}
                        </Button>
                      </PermissionGate>
                    </CardContent>
                  </Card>
                  )}
                </>
              )}
            </div>
          </div>
        </ScreenState>
      </div>
    </section>
  );
}

export default McpServersRoute;
