import { useEffect, useState, type FormEvent } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  EntityLabel,
  Input,
  StatusPill,
  type StatusTone,
} from '../../components/ui';
import { useAuth, useOnlineStatus } from '../../app/auth';
import {
  useConnectMyTeamMcpAuthMutation,
  useDisconnectMyTeamMcpAuthMutation,
  useMyTeamMcpServersQuery,
  useWorkspaceCapabilitiesQuery,
  type MemberTeamMcpServer,
  type TeamSharedIntegration,
  type TeamSharedPlugin,
  type TeamSharedSkill,
} from '../../shell/workspaceCapabilities';

const PILL_STYLE = { paddingInline: '12px', paddingBlock: '4px' } as const;
const BTN_STYLE = { paddingInline: '16px', paddingBlock: '8px' } as const;

export function useCurrentWorkspaceCapabilities() {
  const auth = useAuth();
  const online = useOnlineStatus();
  const query = useWorkspaceCapabilitiesQuery({
    userId: auth.user?.id,
    accountId: auth.user?.accountId,
    enabled: auth.status === 'authenticated' && online,
  });
  return query.data ?? null;
}

export function TeamPolicyBanner({
  testId,
  title,
  description,
}: {
  readonly testId: string;
  readonly title: string;
  readonly description: string;
}) {
  return (
    <div
      role="note"
      data-testid={testId}
      className="flex flex-wrap items-start justify-between gap-3 border px-4 py-3 text-sm"
      style={{
        borderRadius: 'var(--hugo-radius-md)',
        borderColor: 'var(--hugo-status-warn)',
        backgroundColor: 'var(--hugo-surface-panel)',
      }}
    >
      <div className="space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <StatusPill tone="warn" label="Team Policy" style={PILL_STYLE} />
          <span className="font-semibold">{title}</span>
        </div>
        <p className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
          {description}
        </p>
      </div>
    </div>
  );
}

export function TeamMcpServersMemberSection() {
  const auth = useAuth();
  const online = useOnlineStatus();
  const capabilities = useCurrentWorkspaceCapabilities();
  const teamMcpQuery = useMyTeamMcpServersQuery(
    auth.status === 'authenticated' && online && capabilities?.membership_status === 'member',
  );
  const connectMut = useConnectMyTeamMcpAuthMutation();
  const disconnectMut = useDisconnectMyTeamMcpAuthMutation();

  const [connectingServerId, setConnectingServerId] = useState<string | null>(null);
  const [credential, setCredential] = useState('');
  const [accountHint, setAccountHint] = useState('');
  const [feedback, setFeedback] = useState<{ tone: StatusTone; text: string } | null>(null);

  useEffect(() => {
    if (!online) {
      setCredential('');
      setConnectingServerId(null);
    }
  }, [online]);

  useEffect(() => {
    return () => {
      setCredential('');
    };
  }, []);

  if (!capabilities || capabilities.membership_status !== 'member') {
    return null;
  }

  const servers: MemberTeamMcpServer[] =
    teamMcpQuery.data && teamMcpQuery.data.length > 0
      ? teamMcpQuery.data
      : (capabilities.team_mcp_servers ?? []);

  const handleConnectSubmit = async (e: FormEvent, srv: MemberTeamMcpServer) => {
    e.preventDefault();
    const secret = credential.trim();
    if (!secret) {
      setFeedback({ tone: 'warn', text: 'Enter your personal access token or OAuth credential.' });
      return;
    }
    setFeedback(null);
    try {
      await connectMut.mutateAsync({
        serverId: srv.id,
        body: {
          credential: secret,
          account_hint: accountHint.trim() || undefined,
          scopes: srv.required_scopes,
        },
      });
      setCredential('');
      setAccountHint('');
      setConnectingServerId(null);
      setFeedback({
        tone: 'ok',
        text: `Connected your personal account to ${srv.display_name || srv.name}. Your credentials are sealed strictly for your user.`,
      });
    } catch (err) {
      setFeedback({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to connect your personal credentials.',
      });
    }
  };

  const handleDisconnect = async (srv: MemberTeamMcpServer) => {
    setFeedback(null);
    try {
      await disconnectMut.mutateAsync({ serverId: srv.id });
      setFeedback({
        tone: 'info',
        text: `Disconnected your personal credentials from ${srv.display_name || srv.name}.`,
      });
    } catch (err) {
      setFeedback({
        tone: 'error',
        text: err instanceof Error ? err.message : 'Unable to disconnect credentials.',
      });
    }
  };

  return (
    <div className="space-y-4">
      {!capabilities.allow_personal_mcp && (
        <TeamPolicyBanner
          testId="mcp-personal-disabled-banner"
          title="Personal MCP Servers are disabled by your Team"
          description="Your organization administrator has disabled adding personal MCP servers. You can still connect your own account to any Team-Enabled MCP server listed below."
        />
      )}

      {capabilities.allow_personal_mcp && (capabilities.mcp_allowlist?.length ?? 0) > 0 && (
        <div
          data-testid="mcp-allowlist-banner"
          className="space-y-2 border px-4 py-3 text-xs"
          style={{
            borderRadius: 'var(--hugo-radius-md)',
            borderColor: 'var(--hugo-fill-border-strong)',
            backgroundColor: 'var(--hugo-surface-panel)',
          }}
        >
          <div className="flex flex-wrap items-center gap-2">
            <StatusPill tone="info" label="MCP Allow List Active" style={PILL_STYLE} />
            <span style={{ color: 'var(--hugo-ink-secondary)' }}>
              Personal MCP servers must match one of your organization&apos;s approved patterns:
            </span>
          </div>
          <div className="flex flex-wrap gap-2">
            {capabilities.mcp_allowlist.map((pattern) => (
              <code
                key={pattern}
                className="rounded-full border font-mono text-[11px]"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  paddingInline: '10px',
                  paddingBlock: '3px',
                }}
              >
                {pattern}
              </code>
            ))}
          </div>
        </div>
      )}

      {servers.length > 0 && (
        <Card data-testid="team-mcp-servers-section">
          <CardHeader>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div>
                <CardTitle>Team-Enabled MCP Servers</CardTitle>
                <CardDescription>
                  Shared by {capabilities.account_name || capabilities.account_slug}. Each member
                  connects with their own personal authentication — upstream permissions are
                  strictly yours.
                </CardDescription>
              </div>
              <StatusPill tone="ok" label="Per-Member Auth" style={PILL_STYLE} />
            </div>
          </CardHeader>
          <CardContent className="space-y-3">
            {feedback && (
              <div
                role="status"
                data-testid="team-mcp-auth-feedback"
                className="flex items-center gap-2 border px-3 py-2 text-xs"
                style={{
                  borderRadius: 'var(--hugo-radius-sm)',
                  borderColor: 'var(--hugo-fill-border-strong)',
                }}
              >
                <StatusPill
                  tone={feedback.tone}
                  label={feedback.tone === 'ok' ? 'Connected' : feedback.tone === 'error' ? 'Error' : 'Notice'}
                  style={PILL_STYLE}
                />
                <span>{feedback.text}</span>
              </div>
            )}

            {servers.map((srv) => {
              const isConnected = srv.member_auth_status === 'connected';
              const isConnecting = connectingServerId === srv.id;
              return (
                <div
                  key={srv.id}
                  data-testid={`team-mcp-member-row-${srv.id}`}
                  className="space-y-3 border p-3.5"
                  style={{
                    borderRadius: 'var(--hugo-radius-md)',
                    borderColor: 'var(--hugo-fill-border)',
                    backgroundColor: 'var(--hugo-surface-panel)',
                  }}
                >
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-semibold">
                          <EntityLabel
                            id={srv.id}
                            displayName={srv.display_name || srv.name}
                            fallbackLabel="Team MCP Server"
                          />
                        </span>
                        <StatusPill
                          tone={isConnected ? 'ok' : 'warn'}
                          label={isConnected ? 'Connected (Your Auth)' : 'Not Connected'}
                          data-testid={`team-mcp-status-${srv.id}`}
                          style={PILL_STYLE}
                        />
                        <StatusPill
                          tone="info"
                          label={`Own ${srv.auth_type}`}
                          style={PILL_STYLE}
                        />
                      </div>
                      <div className="text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                        <code className="font-mono">{srv.server_url}</code>
                        {srv.member_account_hint ? ` · Signed in as ${srv.member_account_hint}` : ''}
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      {!isConnected ? (
                        <Button
                          type="button"
                          variant="primary"
                          size="sm"
                          data-testid={`team-mcp-connect-${srv.id}`}
                          disabled={!online}
                          style={BTN_STYLE}
                          onClick={() => {
                            setConnectingServerId(isConnecting ? null : srv.id);
                            setCredential('');
                            setAccountHint(auth.user?.email ?? '');
                          }}
                        >
                          Connect my account
                        </Button>
                      ) : (
                        <>
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            data-testid={`team-mcp-reconnect-${srv.id}`}
                            disabled={!online}
                            style={BTN_STYLE}
                            onClick={() => {
                              setConnectingServerId(isConnecting ? null : srv.id);
                              setCredential('');
                              setAccountHint(srv.member_account_hint ?? auth.user?.email ?? '');
                            }}
                          >
                            Rotate my auth
                          </Button>
                          <Button
                            type="button"
                            variant="ghost"
                            size="sm"
                            data-testid={`team-mcp-disconnect-${srv.id}`}
                            disabled={disconnectMut.isPending || !online}
                            style={BTN_STYLE}
                            onClick={() => void handleDisconnect(srv)}
                          >
                            Disconnect
                          </Button>
                        </>
                      )}
                    </div>
                  </div>

                  {isConnecting && (
                    <form
                      onSubmit={(e) => void handleConnectSubmit(e, srv)}
                      className="grid gap-2 border-t pt-3 md:grid-cols-3"
                      style={{ borderColor: 'var(--hugo-fill-border)' }}
                    >
                      <Input
                        type="password"
                        data-testid={`team-mcp-credential-input-${srv.id}`}
                        placeholder={`Your personal ${srv.auth_type} token`}
                        value={credential}
                        onChange={(e) => setCredential(e.target.value)}
                      />
                      <Input
                        data-testid={`team-mcp-hint-input-${srv.id}`}
                        placeholder="Account hint (e.g. your email/handle)"
                        value={accountHint}
                        onChange={(e) => setAccountHint(e.target.value)}
                      />
                      <div className="flex items-center gap-2">
                        <Button
                          type="submit"
                          variant="primary"
                          size="sm"
                          data-testid={`team-mcp-connect-submit-${srv.id}`}
                          disabled={connectMut.isPending}
                          style={BTN_STYLE}
                        >
                          {connectMut.isPending ? 'Saving...' : 'Save My Auth'}
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          style={BTN_STYLE}
                          onClick={() => {
                            setCredential('');
                            setConnectingServerId(null);
                          }}
                        >
                          Cancel
                        </Button>
                      </div>
                    </form>
                  )}
                </div>
              );
            })}
          </CardContent>
        </Card>
      )}
    </div>
  );
}

export function TeamSharedIntegrationsSection({
  items,
  accountName,
}: {
  readonly items: readonly TeamSharedIntegration[];
  readonly accountName: string;
}) {
  if (items.length === 0) return null;
  return (
    <Card data-testid="team-shared-integrations-section">
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle>Team-Enabled Integrations</CardTitle>
            <CardDescription>
              Shared with organization members by {accountName}.
            </CardDescription>
          </div>
          <StatusPill tone="info" label={`${items.length} Team Enabled`} style={PILL_STYLE} />
        </div>
      </CardHeader>
      <CardContent className="flex flex-wrap gap-2">
        {items.map((item) => (
          <div
            key={item.id}
            className="inline-flex items-center gap-2 border text-xs"
            style={{
              borderRadius: 'var(--hugo-radius-md)',
              borderColor: 'var(--hugo-fill-border)',
              backgroundColor: 'var(--hugo-surface-panel)',
              paddingInline: '12px',
              paddingBlock: '6px',
            }}
          >
            <span className="font-semibold">
              <EntityLabel
                id={item.id}
                displayName={item.display_name || item.integration_key}
                fallbackLabel="Integration"
              />
            </span>
            <StatusPill tone="ok" label={item.auth_mode} style={PILL_STYLE} />
          </div>
        ))}
      </CardContent>
    </Card>
  );
}

export function TeamSharedSkillsSection({
  items,
  accountName,
}: {
  readonly items: readonly TeamSharedSkill[];
  readonly accountName: string;
}) {
  if (items.length === 0) return null;
  return (
    <Card data-testid="team-shared-skills-section">
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle>Team Skills Shared With You</CardTitle>
            <CardDescription>Curated organization skills provided by {accountName}.</CardDescription>
          </div>
          <StatusPill tone="info" label={`${items.length} Team Skills`} style={PILL_STYLE} />
        </div>
      </CardHeader>
      <CardContent className="space-y-2">
        {items.map((skill) => (
          <div
            key={skill.id}
            className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
            style={{
              borderRadius: 'var(--hugo-radius-sm)',
              borderColor: 'var(--hugo-fill-border)',
              backgroundColor: 'var(--hugo-surface-panel)',
            }}
          >
            <div>
              <span className="font-semibold">
                <EntityLabel
                  id={skill.id}
                  displayName={skill.display_name || skill.skill_key}
                  fallbackLabel="Team Skill"
                />
              </span>
              {skill.description && (
                <span className="ml-2" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  {skill.description}
                </span>
              )}
            </div>
            <StatusPill tone="ok" label="Team Shared" style={PILL_STYLE} />
          </div>
        ))}
      </CardContent>
    </Card>
  );
}

export function TeamSharedPluginsSection({
  items,
  accountName,
}: {
  readonly items: readonly TeamSharedPlugin[];
  readonly accountName: string;
}) {
  if (items.length === 0) return null;
  return (
    <Card data-testid="team-shared-plugins-section">
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <CardTitle>Team Plugins Shared With You</CardTitle>
            <CardDescription>
              Approved organization plugins curated by {accountName}.
            </CardDescription>
          </div>
          <StatusPill tone="info" label={`${items.length} Team Plugins`} style={PILL_STYLE} />
        </div>
      </CardHeader>
      <CardContent className="space-y-2">
        {items.map((plugin) => (
          <div
            key={plugin.id}
            className="flex flex-wrap items-center justify-between gap-2 border px-3 py-2 text-xs"
            style={{
              borderRadius: 'var(--hugo-radius-sm)',
              borderColor: 'var(--hugo-fill-border)',
              backgroundColor: 'var(--hugo-surface-panel)',
            }}
          >
            <div>
              <span className="font-semibold">
                <EntityLabel
                  id={plugin.id}
                  displayName={plugin.display_name || plugin.plugin_name}
                  fallbackLabel="Team Plugin"
                />
              </span>
              {plugin.pinned_version && (
                <span className="ml-2 font-mono" style={{ color: 'var(--hugo-ink-muted)' }}>
                  v{plugin.pinned_version}
                </span>
              )}
            </div>
            <StatusPill tone="ok" label="Team Approved" style={PILL_STYLE} />
          </div>
        ))}
      </CardContent>
    </Card>
  );
}
