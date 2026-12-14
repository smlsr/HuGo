import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell, type PermissionCheck } from '../../app/index';

const STUB_BUILD_INFO = {
  version: '0.1.0.360.cr036test',
  baseVersion: '0.1.0',
  build: '360',
  commit: 'cr036testcommit00000000000000000000000000',
  shortHash: 'cr036test',
  buildDate: '2026-12-14T12:00:00Z',
};

const FULL_USER_WORKSPACE_PERMS: readonly PermissionCheck[] = [
  { obj: 'account', act: 'read' },
  { obj: 'bot', act: 'read' },
  { obj: 'approval', act: 'read' },
  { obj: 'device', act: 'read' },
  { obj: 'skill', act: 'read' },
  { obj: 'skill', act: 'write' },
  { obj: 'plugin', act: 'read' },
  { obj: 'mcp_server', act: 'read' },
  { obj: 'mcp_server', act: 'write' },
  { obj: 'integration_policy', act: 'read' },
  { obj: 'inference', act: 'use' },
  { obj: 'user_byok', act: 'read' },
  { obj: 'user_byok', act: 'write' },
  { obj: 'model_profile', act: 'read' },
  { obj: 'prompt', act: 'read' },
  { obj: 'storage', act: 'read' },
  { obj: 'self', act: 'read' },
];

const ORG_ADMIN_WORKSPACE_PERMS: readonly PermissionCheck[] = [
  ...FULL_USER_WORKSPACE_PERMS,
  { obj: 'account', act: 'admin' },
  { obj: 'team_permissions', act: 'read' },
  { obj: 'team_permissions', act: 'admin' },
];

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
}

function makeCapabilities(overrides: Record<string, unknown> = {}) {
  return {
    account_id: '01J00000000000000000ACME01',
    account_name: 'Acme Robotics',
    account_slug: 'acme',
    account_kind: 'org',
    membership_status: 'member',
    is_org_admin: false,
    is_platform_admin: false,
    can_access_prompts: false,
    can_access_user_storage: false,
    can_access_portal_storage: true,
    allow_personal_mcp: true,
    mcp_allowlist: ['https://mcp.linear.app/*'],
    allow_personal_integrations: true,
    allow_personal_skills: true,
    allow_personal_plugins: true,
    allow_personal_byok: true,
    cloud_inference_enabled: true,
    allowed_models: ['openai/gpt-5'],
    team_mcp_servers: [
      {
        id: 'tmcp_linear_01',
        account_id: '01J00000000000000000ACME01',
        name: 'team-linear',
        display_name: 'Acme Linear MCP',
        description: 'Linear MCP with per-member OAuth.',
        server_url: 'https://mcp.linear.app/sse',
        transport: 'streamable_http',
        auth_type: 'oauth',
        required_scopes: ['read', 'write'],
        per_member_auth: true,
        enabled: true,
        member_auth_status: 'disconnected',
        member_scopes: [],
      },
    ],
    team_integrations: [],
    team_skills: [],
    team_plugins: [],
    settings_menu: {
      skills: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 0, reason: '' },
      plugins: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 0, reason: '' },
      mcp: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 1, reason: '' },
      integrations: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 0, reason: '' },
      models: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 1, reason: '' },
      byok: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 0, reason: '' },
      prompts: { visible: false, enabled: false, personal_allowed: false, team_shared_count: 0, reason: 'Platform-managed' },
      storage: { visible: false, enabled: false, personal_allowed: false, team_shared_count: 0, reason: 'Managed on Org Portal' },
    },
    ...overrides,
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  window.localStorage.clear();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CR-036 User Workspace Gear + Settings Mode & Team-Permission Dependencies', () => {
  it('AC1: hides Skills downward when NOT in Settings Mode, enters Settings Mode via Gear or Settings menu item with <- Back at top, and exits cleanly', async () => {
    const user = userEvent.setup();
    const caps = makeCapabilities({
      membership_status: 'individual',
      account_kind: 'personal',
      can_access_prompts: true,
      can_access_user_storage: true,
      settings_menu: {
        ...makeCapabilities().settings_menu,
        prompts: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 0, reason: '' },
        storage: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 0, reason: '' },
      },
    });

    const mockFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return json({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true, services: [], runnerd: [] });
      }
      if (url.pathname === '/api/v1/me') {
        return json({ id: 'usr_solo', email: 'solo@individual.test', name: 'Solo User', account_id: 'acct_solo' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return json({ permissions: FULL_USER_WORKSPACE_PERMS });
      }
      if (url.pathname === '/api/v1/accounts/acct_solo') {
        return json({ id: 'acct_solo', slug: 'solo', name: 'Solo Personal', kind: 'personal' });
      }
      if (url.pathname === '/api/v1/me/workspace-capabilities') {
        return json(caps);
      }
      return json({ items: [] });
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: mockFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();

    // NOT in Settings Mode: primary workspace items visible, everything from Skills downward HIDDEN!
    expect(screen.getByTestId('shell-nav')).toHaveAttribute('data-settings-mode', 'false');
    expect(screen.getByTestId('nav-roster')).toBeInTheDocument();
    expect(screen.getByTestId('nav-approvals')).toBeInTheDocument();
    expect(screen.getByTestId('nav-devices')).toBeInTheDocument();
    expect(screen.getByTestId('nav-settings')).toBeInTheDocument();

    expect(screen.queryByTestId('user-settings-back')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-skills')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-plugins')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-mcp')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-integrations')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-models')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-my-byok-models')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-prompts')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-storage')).not.toBeInTheDocument();

    // Enter Settings Mode via lower-left Gear button
    await user.click(screen.getByTestId('user-settings-gear'));
    expect(screen.getByTestId('shell-nav')).toHaveAttribute('data-settings-mode', 'true');
    expect(screen.getByTestId('user-settings-back')).toHaveTextContent('Back');

    // ONLY Skills downward shown; primary workspace items hidden!
    expect(screen.queryByTestId('nav-roster')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-approvals')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-devices')).not.toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByTestId('nav-skills')).toBeInTheDocument();
      expect(screen.getByTestId('nav-plugins')).toBeInTheDocument();
      expect(screen.getByTestId('nav-mcp')).toBeInTheDocument();
      expect(screen.getByTestId('nav-integrations')).toBeInTheDocument();
      expect(screen.getByTestId('nav-models')).toBeInTheDocument();
      expect(screen.getByTestId('nav-my-byok-models')).toBeInTheDocument();
      // Individual user sees BOTH Prompts and Storage!
      expect(screen.getByTestId('nav-prompts')).toBeInTheDocument();
      expect(screen.getByTestId('nav-storage')).toBeInTheDocument();
    });

    // Exit Settings Mode via <- Back
    await user.click(screen.getByTestId('user-settings-back'));
    expect(screen.getByTestId('shell-nav')).toHaveAttribute('data-settings-mode', 'false');
    expect(screen.getByTestId('nav-roster')).toBeInTheDocument();
    expect(screen.queryByTestId('nav-skills')).not.toBeInTheDocument();

    // Re-enter Settings Mode via Settings menu item (`nav-settings`)
    await user.click(screen.getByTestId('nav-settings'));
    expect(screen.getByTestId('shell-nav')).toHaveAttribute('data-settings-mode', 'true');
    expect(screen.getByTestId('user-settings-back')).toBeInTheDocument();
    expect(screen.getByTestId('nav-skills')).toBeInTheDocument();
  });

  it('AC2: enforces Individual vs Org Member vs Org Admin visibility for Prompts and Storage + Org Admin portal Permissions & Storage links', async () => {
    const user = userEvent.setup();

    // 1. Regular Org Member: Prompts HIDDEN, Storage HIDDEN in User Settings
    const memberCaps = makeCapabilities({
      is_org_admin: false,
      can_access_prompts: false,
      can_access_user_storage: false,
    });
    const memberFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return json({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true, services: [], runnerd: [] });
      }
      if (url.pathname === '/api/v1/me') {
        return json({ id: 'usr_mem', email: 'mem@acme.test', name: 'Member', account_id: memberCaps.account_id });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return json({ permissions: FULL_USER_WORKSPACE_PERMS });
      }
      if (url.pathname === `/api/v1/accounts/${memberCaps.account_id}`) {
        return json({ id: memberCaps.account_id, slug: 'acme', name: 'Acme Robotics', kind: 'org' });
      }
      if (url.pathname === '/api/v1/me/workspace-capabilities') {
        return json(memberCaps);
      }
      return json({ items: [] });
    });

    const memberView = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: memberFetch }}
      />,
    );
    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    await user.click(screen.getByTestId('user-settings-gear'));
    await waitFor(() => {
      expect(screen.getByTestId('user-settings-storage-org-note')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('nav-prompts')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-storage')).not.toBeInTheDocument();
    memberView.unmount();

    // 2. Org Admin: Prompts SHOWN in User Settings, User Storage HIDDEN, and Team / Org Admin sidebar shows Permissions + Org Storage
    const adminCaps = makeCapabilities({
      is_org_admin: true,
      can_access_prompts: true,
      can_access_user_storage: false,
      settings_menu: {
        ...makeCapabilities().settings_menu,
        prompts: { visible: true, enabled: true, personal_allowed: true, team_shared_count: 0, reason: '' },
      },
    });
    const adminFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return json({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true, services: [], runnerd: [] });
      }
      if (url.pathname === '/api/v1/me') {
        return json({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner', account_id: adminCaps.account_id });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return json({ permissions: ORG_ADMIN_WORKSPACE_PERMS });
      }
      if (url.pathname === `/api/v1/accounts/${adminCaps.account_id}`) {
        return json({ id: adminCaps.account_id, slug: 'acme', name: 'Acme Robotics', kind: 'org' });
      }
      if (url.pathname === '/api/v1/me/workspace-capabilities') {
        return json(adminCaps);
      }
      return json({ items: [] });
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: adminFetch }}
      />,
    );
    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    await user.click(screen.getByTestId('user-settings-gear'));
    await waitFor(() => {
      expect(screen.getByTestId('nav-prompts')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('nav-storage')).not.toBeInTheDocument();

    // Switch to Team / Org Admin Mode -> Permissions & Org Storage are present
    await user.click(screen.getByTestId('mode-switcher-trigger'));
    await user.click(screen.getByTestId('mode-option-org-admin'));
    await waitFor(() => {
      expect(screen.getByTestId('nav-portal-permissions')).toBeInTheDocument();
      expect(screen.getByTestId('nav-portal-storage')).toBeInTheDocument();
    });
  });

  it('AC3: dynamically disables/badges User Settings menu items per Team Permissions and enforces per-member Team MCP auth connect/disconnect', async () => {
    const user = userEvent.setup();
    let teamMcpConnected = false;
    let connectPayload: Record<string, unknown> | null = null;

    const currentCaps = () =>
      makeCapabilities({
        allow_personal_mcp: false,
        allow_personal_skills: false,
        allow_personal_byok: false,
        team_mcp_servers: [
          {
            id: 'tmcp_linear_01',
            account_id: '01J00000000000000000ACME01',
            name: 'team-linear',
            display_name: 'Acme Linear MCP',
            description: 'Linear MCP with per-member OAuth.',
            server_url: 'https://mcp.linear.app/sse',
            transport: 'streamable_http',
            auth_type: 'oauth',
            required_scopes: ['read', 'write'],
            per_member_auth: true,
            enabled: true,
            member_auth_status: teamMcpConnected ? 'connected' : 'disconnected',
            member_account_hint: teamMcpConnected ? 'member@acme.test' : undefined,
            member_scopes: teamMcpConnected ? ['read', 'write'] : [],
          },
        ],
        settings_menu: {
          ...makeCapabilities().settings_menu,
          skills: {
            visible: true,
            enabled: false,
            personal_allowed: false,
            team_shared_count: 0,
            reason: 'Personal Skills disabled by Team',
          },
          mcp: {
            visible: true,
            enabled: true,
            personal_allowed: false,
            team_shared_count: 1,
            reason: 'Team-Enabled MCP servers only',
          },
          byok: {
            visible: true,
            enabled: false,
            personal_allowed: false,
            team_shared_count: 0,
            reason: 'Personal BYOK disabled by Team',
          },
        },
      });

    const mockFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      const method = input.method.toUpperCase();
      if (url.pathname === '/api/v1/healthz') {
        return json({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true, services: [], runnerd: [] });
      }
      if (url.pathname === '/api/v1/me') {
        return json({
          id: 'usr_mem',
          email: 'member@acme.test',
          name: 'Alex Member',
          account_id: '01J00000000000000000ACME01',
        });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return json({ permissions: FULL_USER_WORKSPACE_PERMS });
      }
      if (url.pathname === '/api/v1/accounts/01J00000000000000000ACME01') {
        return json({ id: '01J00000000000000000ACME01', slug: 'acme', name: 'Acme Robotics', kind: 'org' });
      }
      if (url.pathname === '/api/v1/me/workspace-capabilities') {
        return json(currentCaps());
      }
      if (url.pathname === '/api/v1/me/team-mcp-servers') {
        return json({ items: currentCaps().team_mcp_servers });
      }
      if (url.pathname === '/api/v1/me/team-mcp-servers/tmcp_linear_01/auth') {
        if (method === 'PUT') {
          connectPayload = (await input.json()) as Record<string, unknown>;
          teamMcpConnected = true;
          return json(currentCaps().team_mcp_servers[0]);
        }
        if (method === 'DELETE') {
          teamMcpConnected = false;
          return json(currentCaps().team_mcp_servers[0]);
        }
      }
      if (url.pathname === '/api/v1/mcp/servers') {
        return json({ items: [] });
      }
      return json({ items: [] });
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/mcp'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: mockFetch }}
      />,
    );

    // Direct navigation to /mcp auto-enters Settings Mode and reflects Team Permissions!
    expect(await screen.findByTestId('screen-mcp')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('shell-nav')).toHaveAttribute('data-settings-mode', 'true');
      expect(screen.getByTestId('nav-skills')).toHaveAttribute('data-team-disabled', 'true');
      expect(screen.getByTestId('nav-my-byok-models')).toHaveAttribute('data-team-disabled', 'true');
      expect(screen.getByTestId('nav-mcp')).toHaveAttribute('data-team-policy', 'team-only');
    });

    // Personal MCP creation is disabled with banner; Team-Enabled MCP server shows per-member connect flow
    expect(await screen.findByTestId('mcp-personal-disabled-banner')).toBeInTheDocument();
    expect(screen.getByTestId('mcp-paste-add')).toBeDisabled();
    expect(screen.getByTestId('team-mcp-servers-section')).toBeInTheDocument();
    expect(screen.getByTestId('team-mcp-status-tmcp_linear_01')).toHaveTextContent('Not Connected');

    // Member connects their OWN personal credential
    await user.click(screen.getByTestId('team-mcp-connect-tmcp_linear_01'));
    await user.type(
      screen.getByTestId('team-mcp-credential-input-tmcp_linear_01'),
      'lin_personal_oauth_tok_123',
    );
    await user.click(screen.getByTestId('team-mcp-connect-submit-tmcp_linear_01'));

    await waitFor(() => {
      expect(connectPayload).toMatchObject({
        credential: 'lin_personal_oauth_tok_123',
      });
      expect(screen.getByTestId('team-mcp-status-tmcp_linear_01')).toHaveTextContent(
        'Connected (Your Auth)',
      );
    });

    // Member disconnects their own credential
    await user.click(screen.getByTestId('team-mcp-disconnect-tmcp_linear_01'));
    await waitFor(() => {
      expect(screen.getByTestId('team-mcp-status-tmcp_linear_01')).toHaveTextContent('Not Connected');
    });
  });
});
