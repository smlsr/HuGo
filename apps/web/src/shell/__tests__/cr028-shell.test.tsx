import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell, type PermissionCheck } from '../../app/index';
import {
  HEARTBEAT_FRESHNESS_MS,
  classifyRuntimeConnectivity,
  computeEligibleModes,
  deriveAccountContext,
  inferModeForPath,
  setEventStreamState,
  type AccountContextSummary,
} from '../index';

const STUB_BUILD_INFO = {
  version: '0.1.0.280.cr028test',
  baseVersion: '0.1.0',
  build: '280',
  commit: 'cr028testcommit000000000000000000000000000',
  shortHash: 'cr028test',
  buildDate: '2026-12-13T17:00:00Z',
};

const ALL_THREE_MODE_PERMS: readonly PermissionCheck[] = [
  { obj: 'account', act: 'read' },
  { obj: 'bot', act: 'read' },
  { obj: 'bot', act: 'write' },
  { obj: 'approval', act: 'read' },
  { obj: 'routine', act: 'read' },
  { obj: 'board', act: 'read' },
  { obj: 'calendar', act: 'read' },
  { obj: 'device', act: 'read' },
  { obj: 'device', act: 'write' },
  { obj: 'computer', act: 'read' },
  { obj: 'inference', act: 'use' },
  { obj: 'model_profile', act: 'read' },
  { obj: 'api_key', act: 'admin' },
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
  { obj: 'notification', act: 'read' },
  // Team / Org Admin capabilities
  { obj: 'member', act: 'read' },
  { obj: 'member', act: 'write' },
  { obj: 'policy', act: 'read' },
  { obj: 'policy', act: 'admin' },
  { obj: 'billing', act: 'read' },
  { obj: 'entitlement', act: 'read' },
  { obj: 'audit', act: 'read' },
  { obj: 'oidc_provider', act: 'admin' },
  { obj: 'token_policy', act: 'read' },
  { obj: 'registry', act: 'read' },
  // Platform Admin capabilities
  { obj: 'platform', act: 'read' },
  { obj: 'platform_org', act: 'read' },
  { obj: 'platform_plan', act: 'read' },
  { obj: 'platform_maintenance', act: 'read' },
  { obj: 'platform_admin', act: 'read' },
  { obj: 'platform_secret', act: 'read' },
  { obj: 'platform_otel', act: 'read' },
  { obj: 'platform_bifrost', act: 'read' },
];

const USER_ONLY_PERMS: readonly PermissionCheck[] = [
  { obj: 'account', act: 'read' },
  { obj: 'bot', act: 'read' },
  { obj: 'bot', act: 'write' },
  { obj: 'approval', act: 'read' },
  { obj: 'device', act: 'read' },
  { obj: 'computer', act: 'read' },
  { obj: 'model_profile', act: 'read' },
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
];

const OPERATOR_ONLY_PERMS: readonly PermissionCheck[] = [
  { obj: 'platform', act: 'read' },
  { obj: 'platform', act: 'admin' },
  { obj: 'platform_admin', act: 'read' },
];

interface MockShellFetchOptions {
  me?: Record<string, unknown>;
  account?: Record<string, unknown> | null;
  permissions?: readonly PermissionCheck[];
  devices?: unknown[];
  computers?: unknown[];
  bots?: unknown[];
  runnerd?: unknown[];
  platformAdmins?: unknown[];
}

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

function createMockShellFetch(opts: MockShellFetchOptions = {}) {
  const me = opts.me ?? {
    id: 'usr_super',
    email: 'super@acme.test',
    name: 'Shawn Super',
    account_id: 'acct_acme',
  };
  const accountId = String(me.account_id ?? 'acct_acme');

  return vi.fn(async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return json({
        status: 'ok',
        version: STUB_BUILD_INFO.version,
        allUp: true,
        services: [],
        runnerd: opts.runnerd ?? [],
      });
    }
    if (url.pathname === '/api/v1/me') {
      return json(me);
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return json({ permissions: opts.permissions ?? ALL_THREE_MODE_PERMS });
    }
    if (url.pathname === '/api/v1/me/profile') {
      return json({
        id: me.id,
        email: me.email,
        display_name: me.name,
        timezone: 'America/New_York',
      });
    }
    if (url.pathname === `/api/v1/accounts/${accountId}`) {
      if (opts.account === null) {
        return json({ status: 404 }, 404);
      }
      return json(
        opts.account ?? {
          id: accountId,
          slug: 'acme',
          name: 'Acme Robotics',
          kind: 'org',
          plan_id: 'team',
        },
      );
    }
    if (url.pathname === '/api/v1/platform/admins') {
      return json({
        items: opts.platformAdmins ?? [
          {
            id: 'pa_1',
            email: me.email,
            role: 'platform_admin',
            status: 'active',
          },
        ],
      });
    }
    if (url.pathname === '/api/v1/devices') {
      return json({ items: opts.devices ?? [] });
    }
    if (url.pathname === '/api/v1/computers') {
      return json({ items: opts.computers ?? [] });
    }
    if (url.pathname === '/api/v1/bots') {
      return json({
        items: opts.bots ?? [
          {
            id: 'bot_atlas',
            name: 'atlas',
            placement: 'local',
            instructions: 'Primary ops assistant',
          },
          {
            id: 'bot_scout',
            name: 'scout',
            placement: 'local',
            instructions: 'Research assistant',
          },
        ],
      });
    }
    if (url.pathname === '/api/v1/channels') {
      return json({ items: [] });
    }
    if (url.pathname === '/api/v1/approvals') {
      return json({ items: [] });
    }
    if (url.pathname === '/api/v1/notifications/endpoints') {
      return json({
        items: [
          {
            push_token_id: 'pt_web_1',
            device_name: 'Chrome Web',
            endpoint_kind: 'web',
            eligible_for_notifications: true,
          },
        ],
      });
    }
    if (url.pathname === '/api/v1/api-keys') {
      return json({ items: [{ id: 'ak_1', name: 'Personal CLI key' }] });
    }
    if (
      url.pathname === '/api/v1/members' ||
      url.pathname === '/api/v1/audit' ||
      url.pathname === '/api/v1/policies' ||
      url.pathname === '/api/v1/platform/maintenance'
    ) {
      return json({ items: [] });
    }
    return json({ items: [] }, 200);
  });
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  window.localStorage.clear();
  setEventStreamState('polling');
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  delete document.documentElement.dataset.theme;
});

describe('CR-028 Three-Mode Workspace Switcher, Individual vs Member Status, User Settings Gear, and Bot Server Connectivity Gate', () => {
  it('AC1: Switches cleanly between Platform Admin, Team/Org Admin, and User modes via upward bottom-left picker with exclusive menus, visual framing, localStorage persistence, and deep-link sync', async () => {
    const user = userEvent.setup();
    const fetchStub = createMockShellFetch();
    const history = createMemoryHistory({ initialEntries: ['/'] });

    const firstRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: fetchStub }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();

    // Verify generous horizontal padding on buttons, pills, footer controls, and inputs so text never crowds rounded borders
    expect(screen.getByTestId('shell-theme-toggle').style.paddingLeft).toBe(
      'var(--hugo-control-padding-x-sm, 14px)',
    );
    expect(screen.getByTestId('runtime-status-trigger').style.paddingInline).toBe('14px');
    expect(screen.getByTestId('shell-mode-badge').style.paddingInline).toBe('12px');
    expect(screen.getByTestId('roster-status-pill')).toHaveClass('hugo-pill');
    expect(screen.getByTestId('roster-status-pill').style.paddingLeft).toBe(
      'var(--hugo-pill-padding-x, 12px)',
    );
    expect(screen.getByTestId('roster-new-bot').style.paddingInline).toBe('16px');
    expect(screen.getByTestId('about-dialog-open').style.paddingInline).toBe('14px');
    expect(await screen.findByTestId('roster-search')).toHaveClass('hugo-input');

    // Bottom-left identity bar shows user name + Org membership + active User Mode
    expect(screen.getByTestId('shell-user-name')).toHaveTextContent('Shawn Super');
    await waitFor(() => {
      expect(screen.getByTestId('shell-user-membership')).toHaveTextContent(
        'Acme Robotics · Member',
      );
    });
    expect(screen.getByTestId('shell-root')).toHaveAttribute(
      'data-workspace-mode',
      'user',
    );
    expect(screen.getByTestId('shell-mode-badge')).toHaveTextContent('USER WORKSPACE');
    expect(screen.getByTestId('nav-roster')).toBeInTheDocument();
    // User mode menu MUST NOT mix in Org Admin or Platform Admin items
    expect(screen.queryByTestId('nav-portal-members')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-operator')).not.toBeInTheDocument();

    // Clicking mode-switcher-trigger opens menu UPWARDS (`data-direction="up"`) with all 3 modes
    await user.click(screen.getByTestId('mode-switcher-trigger'));
    const menu = await screen.findByTestId('mode-switcher-menu');
    expect(menu).toHaveAttribute('data-direction', 'up');
    expect(screen.getByTestId('mode-option-platform-admin')).toBeInTheDocument();
    expect(screen.getByTestId('mode-option-org-admin')).toBeInTheDocument();
    expect(screen.getByTestId('mode-option-user')).toBeInTheDocument();

    // Switch to Platform Admin Mode -> distinct visual framing + prominent Teams/Orgs Manager & Platform Audit Logs
    await user.click(screen.getByTestId('mode-option-platform-admin'));
    await waitFor(() => {
      expect(screen.getByTestId('shell-root')).toHaveAttribute(
        'data-workspace-mode',
        'platform-admin',
      );
    });
    expect(screen.getByTestId('shell-mode-badge')).toHaveTextContent('PLATFORM ADMIN');
    expect(screen.getByTestId('nav-operator')).toHaveTextContent('Operator Console');
    expect(screen.getByTestId('nav-platform-orgs')).toHaveTextContent('Manage Organizations');
    expect(screen.getByTestId('nav-platform-users')).toHaveTextContent('Manage Users');
    expect(screen.getByTestId('nav-platform-models')).toHaveTextContent('Models & Keys');
    expect(screen.getByTestId('nav-platform-bifrost')).toHaveTextContent('Bifrost Manager');
    expect(screen.getByTestId('nav-platform-audit')).toHaveTextContent(
      'Platform Audit Logs',
    );
    expect(screen.getByTestId('nav-platform-admins')).toBeInTheDocument();
    expect(screen.getByTestId('nav-platform-secrets')).toBeInTheDocument();
    expect(screen.getByTestId('nav-platform-otel')).toBeInTheDocument();
    // User & Org Admin nav items are excluded from Platform Admin menu
    expect(screen.queryByTestId('nav-roster')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-portal-members')).not.toBeInTheDocument();

    // Clicking Platform Audit Logs opens /audit while staying in Platform Admin Mode
    await user.click(screen.getByTestId('nav-platform-audit'));
    expect(await screen.findByTestId('screen-audit')).toBeInTheDocument();
    expect(screen.getByTestId('shell-root')).toHaveAttribute(
      'data-workspace-mode',
      'platform-admin',
    );

    // Switch to Team / Org Admin Mode -> prominent Team / Org Manager & Audit Logs + Org Rules & Fleet
    await user.click(screen.getByTestId('mode-switcher-trigger'));
    await user.click(screen.getByTestId('mode-option-org-admin'));
    await waitFor(() => {
      expect(screen.getByTestId('shell-root')).toHaveAttribute(
        'data-workspace-mode',
        'org-admin',
      );
    });
    expect(screen.getByTestId('shell-mode-badge')).toHaveTextContent(
      'TEAM / ORG ADMIN',
    );
    expect(screen.getByTestId('nav-portal-members')).toHaveTextContent(
      'Team / Org Manager',
    );
    expect(screen.getByTestId('nav-audit')).toHaveTextContent('Audit Logs');
    expect(screen.getByTestId('nav-portal-policies')).toHaveTextContent(
      'Org Rules & Policies',
    );
    expect(screen.getByTestId('nav-org-fleet')).toHaveTextContent(
      'Org Fleet & Bot Servers',
    );
    expect(screen.getByTestId('nav-model-profiles')).toHaveTextContent(
      'Team BYOK & Enabled Models',
    );
    expect(screen.getByTestId('nav-model-profiles')).toHaveAttribute(
      'href',
      '/model-profiles',
    );
    expect(screen.queryByTestId('nav-roster')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-operator')).not.toBeInTheDocument();

    // Clicking Team BYOK & Enabled Models navigates to /model-profiles while staying in Org Admin Mode
    await user.click(screen.getByTestId('nav-model-profiles'));
    expect(await screen.findByTestId('screen-model-profiles')).toBeInTheDocument();
    expect(screen.getByTestId('shell-root')).toHaveAttribute(
      'data-workspace-mode',
      'org-admin',
    );

    // Reloading at `/` preserves persisted `org-admin` mode and routes to the Org Admin landing screen
    firstRender.unmount();
    const reloadHistory = createMemoryHistory({ initialEntries: ['/'] });
    const secondRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={reloadHistory}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: fetchStub }}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId('shell-root')).toHaveAttribute(
        'data-workspace-mode',
        'org-admin',
      );
      expect(reloadHistory.location.pathname).toBe('/portal/members');
    });

    // Deep-linking directly to `/admin/platform/admins` syncs active mode to `platform-admin`
    await act(async () => {
      reloadHistory.push('/admin/platform/admins');
    });
    await waitFor(() => {
      expect(screen.getByTestId('shell-root')).toHaveAttribute(
        'data-workspace-mode',
        'platform-admin',
      );
    });
    secondRender.unmount();
  });

  it('AC1b: Distinguishes individual vs member status — individual users never receive Team / Org Admin Mode and single-mode users see no mode switcher dropdown', async () => {
    const user = userEvent.setup();

    // 1. Standalone Individual user (personal account) even with account-level perms -> ONLY User Mode, static footer, NO switcher
    const individualOnlyRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: createMockShellFetch({
            me: {
              id: 'usr_solo',
              email: 'solo@example.test',
              name: 'Solo Builder',
              account_id: 'acct_personal_solo',
              account_kind: 'personal',
            },
            account: {
              id: 'acct_personal_solo',
              slug: 'personal-solo',
              name: 'Solo Personal',
              kind: 'personal',
              plan_id: 'personal',
            },
            permissions: [
              ...USER_ONLY_PERMS,
              { obj: 'member', act: 'write' },
              { obj: 'billing', act: 'read' },
              { obj: 'audit', act: 'read' },
            ],
          }),
        }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    expect(screen.getByTestId('shell-user-membership')).toHaveTextContent('Individual');
    expect(screen.getByTestId('shell-mode-static')).toBeInTheDocument();
    expect(screen.queryByTestId('mode-switcher-trigger')).not.toBeInTheDocument();
    expect(screen.getByTestId('user-settings-gear')).toBeInTheDocument();
    individualOnlyRender.unmount();

    // 2. Standalone Individual user who ALSO holds platform_admin -> gets ONLY Platform Admin + User (never Team / Org Admin Mode!)
    const individualPlatformAdminRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: createMockShellFetch({
            me: {
              id: 'usr_solo_pa',
              email: 'solopa@hugo.test',
              name: 'Solo Platform Admin',
              account_id: 'acct_personal_pa',
              membership_status: 'individual',
            },
            account: {
              id: 'acct_personal_pa',
              slug: 'personal-pa',
              name: 'Personal',
              kind: 'personal',
              plan_id: 'personal',
            },
            permissions: ALL_THREE_MODE_PERMS,
          }),
        }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    expect(screen.getByTestId('shell-user-membership')).toHaveTextContent('Individual');
    await user.click(screen.getByTestId('mode-switcher-trigger'));
    expect(screen.getByTestId('mode-option-platform-admin')).toBeInTheDocument();
    expect(screen.getByTestId('mode-option-user')).toBeInTheDocument();
    expect(screen.queryByTestId('mode-option-org-admin')).not.toBeInTheDocument();
    individualPlatformAdminRender.unmount();

    // 3. Pure Platform Operator -> single mode (platform-admin), static label, NO switcher, NO user-settings-gear
    const operatorRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/operator'] })}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: createMockShellFetch({
            me: {
              id: 'usr_op',
              email: 'operator@hugo.test',
              name: 'HUGO Operator',
            },
            account: null,
            permissions: OPERATOR_ONLY_PERMS,
          }),
        }}
      />,
    );

    expect(await screen.findByTestId('screen-operator')).toBeInTheDocument();
    expect(screen.getByTestId('shell-root')).toHaveAttribute(
      'data-workspace-mode',
      'platform-admin',
    );
    expect(screen.getByTestId('shell-mode-static')).toBeInTheDocument();
    expect(screen.queryByTestId('mode-switcher-trigger')).not.toBeInTheDocument();
    expect(screen.queryByTestId('user-settings-gear')).not.toBeInTheDocument();
    operatorRender.unmount();

    // 4. Regular Org Member (no org-admin perms) -> single mode (user), shows Org Member, NO switcher
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: createMockShellFetch({
            me: {
              id: 'usr_member',
              email: 'member@acme.test',
              name: 'Acme Member',
              account_id: 'acct_acme',
            },
            permissions: USER_ONLY_PERMS,
          }),
        }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('shell-user-membership')).toHaveTextContent(
        'Acme Robotics · Member',
      );
    });
    expect(screen.getByTestId('shell-mode-static')).toBeInTheDocument();
    expect(screen.queryByTestId('mode-switcher-trigger')).not.toBeInTheDocument();
    expect(screen.getByTestId('user-settings-gear')).toBeInTheDocument();
  });

  it('AC2: Renders lower-left User Settings gear icon strictly in User Mode, opens User Settings panel with all 5 tabs, and hides it in Org Admin and Platform Admin modes', async () => {
    const user = userEvent.setup();
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: createMockShellFetch() }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();

    // User Mode -> gear button visible; clicking enters User Settings Mode (`<- Back` + Skills downward)
    const gear = screen.getByTestId('user-settings-gear');
    expect(gear).toBeInTheDocument();
    await user.click(gear);
    expect(await screen.findByTestId('user-settings-back')).toBeInTheDocument();

    // Open Quick Preferences & Profile drawer with all 5 tabs inside Settings Mode
    await user.click(screen.getByTestId('user-settings-quick-open'));

    expect(await screen.findByTestId('user-settings-panel')).toBeInTheDocument();
    expect(screen.getByTestId('user-settings-section-profile')).toBeInTheDocument();

    // Exercise all 5 User Mode settings tabs
    await user.click(screen.getByTestId('user-settings-tab-notifications'));
    expect(
      await screen.findByTestId('user-settings-section-notifications'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('user-settings-tab-byok'));
    expect(await screen.findByTestId('user-settings-section-byok')).toBeInTheDocument();
    expect(screen.getByTestId('user-settings-tab-byok')).toHaveTextContent(
      'Personal BYOK & Models',
    );
    expect(screen.getByTestId('user-settings-section-byok')).toHaveTextContent(
      'Configure your personal BYOK keys and custom models for your bots; direct provider connection, separate from Cloud Bifrost.',
    );
    expect(screen.getByTestId('user-settings-open-byok')).toHaveTextContent(
      'Personal BYOK & Models',
    );

    await user.click(screen.getByTestId('user-settings-tab-devices'));
    expect(
      await screen.findByTestId('user-settings-section-devices'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('user-settings-tab-preferences'));
    expect(
      await screen.findByTestId('user-settings-section-preferences'),
    ).toBeInTheDocument();

    // Clicking Personal BYOK & Models inside User Settings closes panel and navigates to /model-profiles
    await user.click(screen.getByTestId('user-settings-tab-byok'));
    await user.click(screen.getByTestId('user-settings-open-byok'));
    expect(await screen.findByTestId('screen-model-profiles')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByTestId('user-settings-panel')).not.toBeInTheDocument();
    });

    // Switch to Team / Org Admin Mode -> gear button hidden
    await user.click(screen.getByTestId('mode-switcher-trigger'));
    await user.click(screen.getByTestId('mode-option-org-admin'));
    await waitFor(() => {
      expect(screen.getByTestId('shell-root')).toHaveAttribute(
        'data-workspace-mode',
        'org-admin',
      );
    });
    expect(screen.queryByTestId('user-settings-gear')).not.toBeInTheDocument();

    // Switch to Platform Admin Mode -> gear button hidden
    await user.click(screen.getByTestId('mode-switcher-trigger'));
    await user.click(screen.getByTestId('mode-option-platform-admin'));
    await waitFor(() => {
      expect(screen.getByTestId('shell-root')).toHaveAttribute(
        'data-workspace-mode',
        'platform-admin',
      );
    });
    expect(screen.queryByTestId('user-settings-gear')).not.toBeInTheDocument();
  });

  it('AC3 & AC4: Upper-right RuntimeConnectivityBar reports accurate Local Bot Servers & Companions, ignores stale seeded heartbeats, and gates roster-new-bot until a Bot Server is connected', async () => {
    const user = userEvent.setup();

    // 1. Seeded devices/computers with STALE heartbeats (months old) -> 0 connected Bot Servers, 0 Companions, New Bot DISABLED
    const staleRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: createMockShellFetch({
            devices: [
              {
                id: 'dev_stale_hugod',
                name: 'stale-macbook-hugod',
                kind: 'hugod',
                status: 'online',
                version: '0.1.0',
                last_seen_at: '2026-01-08T11:55:00Z',
              },
            ],
            computers: [
              {
                id: 'cmp_stale',
                name: 'stale-macos-companion',
                provider: 'macos',
                state: 'running',
                last_active_at: '2026-01-08T11:50:00Z',
              },
            ],
          }),
        }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('runtime-status-trigger')).toHaveTextContent(
        'No Bot Server · 0 Companions',
      );
    });
    expect(screen.getByTestId('roster-status-pill')).toHaveTextContent('No Bot Server');
    expect(screen.getByTestId('roster-new-bot')).toBeDisabled();
    expect(screen.getByTestId('roster-new-bot')).toHaveAttribute('aria-disabled', 'true');
    expect(screen.getByTestId('roster-new-bot-gate-reason')).toHaveTextContent(
      'Connect a Bot Server first to create a new bot',
    );

    // Open upper-right connectivity popover and inspect details
    await user.click(screen.getByTestId('runtime-status-trigger'));
    expect(await screen.findByTestId('runtime-status-popover')).toBeInTheDocument();
    expect(screen.getByTestId('runtime-bot-servers-section')).toHaveTextContent(
      'stale-macbook-hugod',
    );
    expect(screen.getByTestId('runtime-bot-servers-section')).toHaveTextContent(
      '0 connected',
    );
    expect(screen.getByTestId('runtime-event-stream-status')).toHaveTextContent(
      'Platform Event Stream',
    );
    expect(screen.getByTestId('runtime-pair-bot-server')).toBeInTheDocument();
    staleRender.unmount();

    // 2. Live Local Bot Server (fresh heartbeat) + 2 fresh Companions (macOS + iOS) -> New Bot ENABLED
    const nowIso = new Date().toISOString();
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{
          fetch: createMockShellFetch({
            devices: [
              {
                id: 'dev_live_hugod',
                name: 'shawn-mac-studio-hugod',
                kind: 'hugod',
                status: 'online',
                version: '0.1.0',
                last_seen_at: nowIso,
              },
              {
                id: 'dev_live_ios',
                name: 'Shawn iPhone',
                kind: 'ios',
                status: 'online',
                version: '0.1.0',
                last_seen_at: nowIso,
              },
            ],
            computers: [
              {
                id: 'cmp_live_macos',
                name: 'macbook-pro-companion',
                provider: 'macos',
                state: 'running',
                last_active_at: nowIso,
              },
            ],
          }),
        }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('runtime-status-trigger')).toHaveTextContent(
        '1 Local Bot Server · 2 Companions',
      );
    });
    expect(screen.getByTestId('roster-status-pill')).toHaveTextContent(
      'Bot Server Online',
    );
    expect(screen.queryByTestId('roster-new-bot-gate-reason')).not.toBeInTheDocument();

    // Popover shows Local Bot Server with named bots (`atlas`, `scout`) + both Companions
    await user.click(screen.getByTestId('runtime-status-trigger'));
    expect(await screen.findByTestId('runtime-status-popover')).toBeInTheDocument();
    expect(screen.getByTestId('runtime-bot-server-bots')).toHaveTextContent(
      'Named bots: atlas, scout',
    );
    expect(screen.getByTestId('runtime-companions-section')).toHaveTextContent(
      'Shawn iPhone',
    );
    expect(screen.getByTestId('runtime-companions-section')).toHaveTextContent(
      'macbook-pro-companion',
    );
    await user.click(screen.getByTestId('runtime-status-close'));

    // Clicking enabled roster-new-bot opens /bots/new
    await user.click(screen.getByTestId('roster-new-bot'));
    expect(await screen.findByTestId('screen-create-bot')).toBeInTheDocument();
  });

  it('AC5: Unit tests freshness boundary, duplicate Bot Server names, endpoint_kind mobile classification, reauth preservation, and mode route inference', () => {
    const nowMs = Date.parse('2026-12-13T17:00:00Z');
    const freshTs = new Date(nowMs - HEARTBEAT_FRESHNESS_MS + 30_000).toISOString();
    const staleTs = new Date(nowMs - HEARTBEAT_FRESHNESS_MS - 30_000).toISOString();

    const classified = classifyRuntimeConnectivity({
      nowMs,
      online: true,
      eventStreamState: 'live',
      devices: [
        {
          id: 'd1',
          name: 'studio-hugod',
          kind: 'desktop',
          token_class: 'companion_daemon',
          last_seen_at: freshTs,
        },
        {
          id: 'd2',
          name: 'studio-hugod',
          kind: 'desktop',
          token_class: 'companion_daemon',
          last_seen_at: staleTs,
        },
        {
          id: 'd3',
          name: 'pixel-phone',
          kind: 'desktop',
          endpoint_kind: 'android',
          reauth_required: true,
          last_seen_at: freshTs,
        },
        {
          id: 'd4',
          name: 'shawn-iphone',
          kind: 'desktop',
          endpoint_kind: 'ios',
          last_seen_at: freshTs,
        },
      ],
      computers: [
        // Linked to reauth_required d3 -> must NOT override reauth block
        {
          id: 'cmp_reauth',
          device_id: 'd3',
          name: 'pixel-phone',
          provider: 'android',
          state: 'running',
          last_active_at: freshTs,
        },
      ],
      bots: [
        { id: 'b1', name: 'atlas', placement: 'local' },
        { id: 'b2', name: 'cloud-relay', placement: 'cloud' },
      ],
    });

    // Duplicate-named Bot Servers are keyed by ID so the stale one never overwrites the connected one
    expect(classified.connectedBotServers).toBe(1);
    expect(classified.botServers).toHaveLength(2);
    expect(classified.botServers[0]?.id).toBe('d1');
    expect(classified.botServers[0]?.bots.map((b) => b.name)).toEqual(['atlas']);
    expect(classified.botServers[1]?.id).toBe('d2');
    expect(classified.botServers[1]?.connected).toBe(false);

    // Paired iPhone (`kind: desktop`, `endpoint_kind: ios`) is a Companion (never a Bot Server);
    // pixel-phone stays blocked by `reauth_required` even with a running computer record.
    expect(classified.connectedCompanions).toBe(1);
    expect(classified.companions.find((c) => c.id === 'd4')?.platformLabel).toBe('iOS Companion');
    expect(classified.companions.find((c) => c.id === 'd3')?.connected).toBe(false);
    expect(classified.companions.find((c) => c.id === 'd3')?.stateLabel).toBe('Re-auth required');
    expect(classified.summaryLabel).toBe('1 Local Bot Server · 1 Companion');

    // Individual account never gets org-admin even with org-admin perms
    const individualCtx: AccountContextSummary = { status: 'individual' };
    const allowAll = () => true;
    expect(computeEligibleModes(allowAll, individualCtx)).toEqual([
      'platform-admin',
      'user',
    ]);

    // /audit preserves active mode between platform-admin and org-admin;
    // shared non-platform routes transition cleanly out of platform-admin.
    const allModes = ['platform-admin', 'org-admin', 'user'] as const;
    expect(inferModeForPath('/audit', allModes, 'platform-admin')).toBe('platform-admin');
    expect(inferModeForPath('/audit', allModes, 'org-admin')).toBe('org-admin');
    expect(inferModeForPath('/operator', allModes, 'user')).toBe('platform-admin');
    expect(inferModeForPath('/portal/members', allModes, 'user')).toBe('org-admin');
    expect(inferModeForPath('/devices', allModes, 'org-admin')).toBeNull();
    expect(inferModeForPath('/devices', allModes, 'platform-admin')).toBe('user');
  });

  it('AC6: Regression coverage for Bugbot findings (JIT personal accounts, desktop+companion_daemon host classification, runtime 500 error surfacing, dual S38 cmdk items, notification:read non-spinning, and ARIA focus nav)', async () => {
    const user = userEvent.setup();

    // 1. Live Google JIT personal workspace (no explicit `kind` field, plan_id: 'free') -> classified as 'individual'
    const jitCtx = deriveAccountContext(
      {
        id: 'usr_jit',
        email: 'shawn@gmail.com',
        name: 'Shawn',
        accountId: '01J00000000000000000AB12',
      },
      {
        id: '01J00000000000000000AB12',
        name: "Shawn's Workspace",
        slug: 'shawn-0000ab12',
        plan_id: 'free',
      },
    );
    expect(jitCtx.status).toBe('individual');
    expect(computeEligibleModes(() => true, jitCtx)).toEqual(['platform-admin', 'user']);

    // 2. Host Bot Server with kind='desktop' + Postgres default token_class='companion_daemon' -> Bot Server, NOT Companion
    const nowMs = Date.parse('2026-12-13T17:30:00Z');
    const freshTs = new Date(nowMs - 30_000).toISOString();
    const hostClassification = classifyRuntimeConnectivity({
      nowMs,
      online: true,
      eventStreamState: 'polling',
      devices: [
        {
          id: 'dev_host_1',
          name: 'acme-host-01',
          kind: 'desktop',
          token_class: 'companion_daemon',
          last_seen_at: freshTs,
        },
        {
          id: 'dev_comp_1',
          name: 'acme-companion-01',
          kind: 'companion',
          token_class: 'companion_daemon',
          last_seen_at: freshTs,
        },
      ],
      computers: [],
      bots: [{ id: 'b1', name: 'atlas', placement: 'local' }],
    });
    expect(hostClassification.connectedBotServers).toBe(1);
    expect(hostClassification.connectedCompanions).toBe(1);
    expect(hostClassification.botServers[0]?.name).toBe('acme-host-01');
    expect(hostClassification.companions[0]?.name).toBe('acme-companion-01');

    // 3. Verify runtime 500 error surfacing, dual S38 Command Palette items, notification:read non-spinning, and ARIA focus nav
    const seenUrls: string[] = [];
    const baseFetch = createMockShellFetch({
      permissions: ALL_THREE_MODE_PERMS.filter((p) => p.obj !== 'notification'),
      devices: [],
    });
    const spyingFetch = vi.fn(async (input: Request): Promise<Response> => {
      seenUrls.push(input.url);
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/devices') {
        return json({ title: 'Upstream failure', status: 503 }, 503);
      }
      return baseFetch(input);
    });

    const firstRender = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: spyingFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    // Runtime 503 surfaces error state rather than falsely claiming zero paired Bot Servers
    await waitFor(() => {
      expect(screen.getByTestId('runtime-status-trigger')).toHaveTextContent(
        'Bot Server Status Unavailable',
      );
    });
    expect(screen.getByTestId('roster-status-pill')).toHaveTextContent('Status Unavailable');

    // RuntimeConnectivityBar focus management: open focuses popover, Escape restores trigger focus
    const runtimeTrigger = screen.getByTestId('runtime-status-trigger');
    await user.click(runtimeTrigger);
    expect(await screen.findByTestId('runtime-status-error')).toBeInTheDocument();
    expect(document.activeElement).toBe(screen.getByTestId('runtime-status-popover'));
    await user.keyboard('{Escape}');
    await waitFor(() => {
      expect(screen.queryByTestId('runtime-status-popover')).not.toBeInTheDocument();
    });
    expect(document.activeElement).toBe(runtimeTrigger);

    // Command Palette retains BOTH org-model-profiles AND User S38 Model Profiles
    await user.click(screen.getByTestId('cmdk-open'));
    expect(await screen.findByTestId('cmdk-item-org-model-profiles')).toBeInTheDocument();
    expect(screen.getByTestId('cmdk-item-S38')).toBeInTheDocument();
    await user.keyboard('{Escape}');

    // Mode switcher menu keyboard focus management (open -> ArrowDown -> Escape returns focus to trigger)
    const switcherTrigger = screen.getByTestId('mode-switcher-trigger');
    await user.click(switcherTrigger);
    expect(await screen.findByTestId('mode-switcher-menu')).toBeInTheDocument();
    expect(document.activeElement).toBe(screen.getByTestId('mode-option-user'));
    await user.keyboard('{ArrowDown}');
    expect(document.activeElement).toBe(screen.getByTestId('mode-option-platform-admin'));
    await user.keyboard('{Escape}');
    await waitFor(() => {
      expect(screen.queryByTestId('mode-switcher-menu')).not.toBeInTheDocument();
    });
    expect(document.activeElement).toBe(switcherTrigger);

    // User Settings tabs: WAI-ARIA tabpanel + ArrowRight navigation + non-spinning Notifications tab without notification:read
    await user.click(screen.getByTestId('user-settings-gear'));
    await user.click(await screen.findByTestId('user-settings-quick-open'));
    const profileTab = await screen.findByTestId('user-settings-tab-profile');
    expect(profileTab).toHaveAttribute('aria-controls', 'user-settings-panel-profile');
    expect(screen.getByRole('tabpanel')).toHaveAttribute(
      'aria-labelledby',
      'user-settings-tab-profile',
    );
    profileTab.focus();
    await user.keyboard('{ArrowRight}');
    expect(screen.getByTestId('user-settings-tab-notifications')).toHaveAttribute(
      'aria-selected',
      'true',
    );
    expect(
      await screen.findByTestId('user-settings-notifications-no-perm'),
    ).toBeInTheDocument();
    expect(
      seenUrls.some((u) => u.includes('/api/v1/notifications/endpoints')),
    ).toBe(false);
    firstRender.unmount();

    // 4. Shared QueryClient across user sessions never leaks User A's Bot Servers or profile PII to User B
    const sharedQueryClient = makeQueryClient();
    const userAFetch = createMockShellFetch({
      me: {
        id: 'usr_alpha',
        email: 'alpha@acme.test',
        name: 'Alpha Admin',
        account_id: 'acct_alpha',
      },
      account: { id: 'acct_alpha', name: 'Alpha Org', slug: 'alpha', kind: 'org' },
      permissions: USER_ONLY_PERMS,
      devices: [
        {
          id: 'dev_alpha_1',
          name: 'alpha-private-hugod',
          kind: 'desktop',
          last_seen_at: new Date().toISOString(),
        },
      ],
    });
    const renderA = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={sharedQueryClient}
        apiOptions={{ fetch: userAFetch }}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId('runtime-status-trigger')).toHaveTextContent(
        '1 Local Bot Server · 0 Companions',
      );
    });
    await user.click(screen.getByTestId('user-settings-gear'));
    await user.click(await screen.findByTestId('user-settings-quick-open'));
    expect(await screen.findByText('alpha@acme.test')).toBeInTheDocument();
    renderA.unmount();

    const userBFetch = createMockShellFetch({
      me: {
        id: 'usr_beta',
        email: 'beta@other.test',
        name: 'Beta Member',
        account_id: 'acct_beta',
      },
      account: { id: 'acct_beta', name: 'Beta Org', slug: 'beta', kind: 'org' },
      permissions: USER_ONLY_PERMS,
      devices: [],
    });
    const renderB = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        queryClient={sharedQueryClient}
        apiOptions={{ fetch: userBFetch }}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId('runtime-status-trigger')).toHaveTextContent(
        'No Bot Server · 0 Companions',
      );
    });
    await user.click(screen.getByTestId('user-settings-gear'));
    await user.click(await screen.findByTestId('user-settings-quick-open'));
    expect(await screen.findByText('beta@other.test')).toBeInTheDocument();
    expect(screen.queryByText('alpha@acme.test')).not.toBeInTheDocument();
    renderB.unmount();
  });
});
