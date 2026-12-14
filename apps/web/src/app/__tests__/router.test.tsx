import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  PermissionGate,
  SHELL_NAV_ITEMS,
  ShellScreenView,
  WEB_SCREEN_ROUTES,
  WebAppShell,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  parsePermissions,
  sanitizeRedirectPath,
  type AuthUser,
  type PermissionCheck,
} from '../index';
import { USER_SETTINGS_NAV_IDS } from '../../shell';

const STUB_BUILD_INFO = {
  version: '0.1.0.184.9d6463c87',
  baseVersion: '0.1.0',
  build: '184',
  commit: '9d6463c87ba2689428e5228e939e458c44136826',
  shortHash: '9d6463c87',
  buildDate: '2026-10-27T14:00:00Z',
};

const MATCHING_FLEET_REPORT = {
  status: 'ok',
  service: 'hugo-cloud-api',
  mode: 'live',
  checkedAt: '2026-10-27T15:00:00Z',
  version: STUB_BUILD_INFO.version,
  baseVersion: STUB_BUILD_INFO.baseVersion,
  build: STUB_BUILD_INFO.build,
  shortHash: STUB_BUILD_INFO.shortHash,
  allUp: true,
  allVersionMatch: true,
  totalServices: 1,
  upServices: 1,
  matchedServices: 1,
  services: [
    {
      service: 'hugo-cloud-api',
      program: 'Platform',
      module: 'API',
      kind: 'gateway',
      status: 'ok',
      version: STUB_BUILD_INFO.version,
      versionMatch: true,
    },
  ],
  runnerd: [],
};

const OWNER_USER: AuthUser = {
  id: 'usr_owner',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: 'acct_acme',
};

const FULL_PERMISSIONS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'bot', act: 'write' },
  { obj: 'conversation', act: 'read' },
  { obj: 'approval', act: 'read' },
  { obj: 'routine', act: 'read' },
  { obj: 'skill', act: 'read' },
  { obj: 'plugin', act: 'read' },
  { obj: 'mcp_server', act: 'read' },
  { obj: 'computer', act: 'read' },
  { obj: 'computer', act: 'control' },
  { obj: 'teach', act: 'read' },
  { obj: 'device', act: 'read' },
  { obj: 'device', act: 'write' },
  { obj: 'inference', act: 'use' },
  { obj: 'team_inference', act: 'read' },
  { obj: 'team_inference', act: 'admin' },
  { obj: 'team_permissions', act: 'read' },
  { obj: 'team_permissions', act: 'admin' },
  { obj: 'storage', act: 'read' },
  { obj: 'user_byok', act: 'read' },
  { obj: 'user_byok', act: 'write' },
  { obj: 'platform_jev', act: 'read' },
  { obj: 'platform_jev', act: 'write' },
  { obj: 'team_jev', act: 'read' },
  { obj: 'team_jev', act: 'admin' },
  { obj: 'user_jev', act: 'read' },
  { obj: 'user_jev', act: 'write' },
  { obj: 'api_key', act: 'admin' },
  { obj: 'memory', act: 'read' },
  { obj: 'channel', act: 'read' },
  { obj: 'audit', act: 'read' },
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
  { obj: 'billing', act: 'read' },
  { obj: 'entitlement', act: 'read' },
  { obj: 'member', act: 'read' },
  { obj: 'oidc_provider', act: 'admin' },
  { obj: 'policy', act: 'read' },
  { obj: 'token_policy', act: 'read' },
  { obj: 'token_policy', act: 'admin' },
  { obj: 'registry', act: 'read' },
  { obj: 'platform', act: 'read' },
  { obj: 'prompt', act: 'read' },
  { obj: 'board', act: 'read' },
  { obj: 'dm', act: 'read' },
  { obj: 'kv', act: 'read' },
  { obj: 'calendar', act: 'read' },
  { obj: 'run', act: 'read' },
  { obj: 'attachment', act: 'read' },
];

const VIEWER_PERMISSIONS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'approval', act: 'read' },
  { obj: 'routine', act: 'read' },
  { obj: 'skill', act: 'read' },
  { obj: 'plugin', act: 'read' },
  { obj: 'mcp_server', act: 'read' },
  { obj: 'computer', act: 'read' },
  { obj: 'device', act: 'read' },
  { obj: 'self', act: 'read' },
  { obj: 'entitlement', act: 'read' },
  { obj: 'member', act: 'read' },
  { obj: 'policy', act: 'read' },
  { obj: 'registry', act: 'read' },
];

const OPERATOR_PERMISSIONS: readonly PermissionCheck[] = [
  { obj: 'platform', act: 'read' },
  { obj: 'platform', act: 'admin' },
  { obj: 'registry', act: 'admin' },
];

function createStubFetch(handlers?: {
  meStatus?: number;
  meBody?: Record<string, unknown>;
  permStatus?: number;
  permBody?: Record<string, unknown>;
  devicesBody?: Record<string, unknown>;
  onLogout?: (req: Request) => void;
}) {
  return vi.fn(async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return new Response(JSON.stringify(MATCHING_FLEET_REPORT), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/devices') {
      return new Response(
        JSON.stringify(handlers?.devicesBody ?? { items: [] }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/computers') {
      return new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/accounts/acct_acme') {
      return new Response(
        JSON.stringify({
          id: 'acct_acme',
          slug: 'acme',
          name: 'Acme Robotics',
          kind: 'org',
          plan_id: 'team',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/me') {
      const status = handlers?.meStatus ?? 401;
      return new Response(
        JSON.stringify(
          handlers?.meBody ??
            (status === 200
              ? { id: OWNER_USER.id, email: OWNER_USER.email, name: OWNER_USER.name, account_id: OWNER_USER.accountId }
              : { type: 'about:blank', title: 'Unauthorized', status: 401, code: 'invalid_credentials' }),
        ),
        { status, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/me/permissions') {
      const status = handlers?.permStatus ?? 200;
      return new Response(
        JSON.stringify(handlers?.permBody ?? { permissions: FULL_PERMISSIONS }),
        { status, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/auth/refresh') {
      return new Response(
        JSON.stringify({ type: 'about:blank', title: 'Unauthorized', status: 401, code: 'invalid_credentials' }),
        { status: 401, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/auth/logout') {
      handlers?.onLogout?.(input);
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/platform/jev') {
      return new Response(
        JSON.stringify({
          settings: {
            enabled: true,
            classifier_model: 'gemini-2.5-flash',
            dip_fee_micros: 500,
            dip_price_per_1k_usd: '$0.5000',
            dip_sku: 'jev-decision-dip',
            include_classifier_tokens: true,
            version: 1,
            updated_by: 'platform-admin@hugo.local',
            updated_at: '2026-12-14T00:00:00Z',
          },
          classifier_candidates: ['gemini-2.5-flash', 'gemini-3-flash'],
          metrics: {
            total_dips: 0,
            cloud_dips_billed: 0,
            byok_dips_billed: 0,
            team_byok_dips_billed: 0,
            personal_byok_dips_billed: 0,
            total_dip_revenue_micros: 0,
          },
          profiles: [],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/team/jev') {
      return new Response(
        JSON.stringify({
          account_id: 'acct_acme',
          account_name: 'Acme Robotics',
          account_kind: 'org',
          allow_personal_routing_profiles: true,
          platform_profiles_configured: true,
          enabled_platform_profile_ids: [],
          dip_fee_micros: 500,
          jev_enabled: true,
          platform_profiles: [],
          team_profiles: [],
          version: 1,
          updated_by: 'owner@acme.test',
          updated_at: '2026-12-14T00:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/me/jev') {
      return new Response(
        JSON.stringify({
          account_id: 'acct_acme',
          account_name: 'Acme Robotics',
          account_kind: 'org',
          user_id: OWNER_USER.id,
          user_display_name: OWNER_USER.name,
          can_manage_personal_profiles: true,
          personal_profiles_policy_notice: 'Allowed.',
          jev_enabled: true,
          dip_fee_micros: 500,
          platform_profiles: [],
          team_profiles: [],
          personal_profiles: [],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/token-policies') {
      return new Response(
        JSON.stringify({
          items: [
            {
              token_class: 'web_session',
              access_ttl_seconds: 900,
              max_lifetime_seconds: 2592000,
              idle_expiry_seconds: 604800,
              reauth_notify_before_seconds: 300,
              platform_min_access_ttl_seconds: 60,
              platform_max_lifetime_seconds: 7776000,
              updated_at: '2026-12-12T12:00:00Z',
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    return new Response(JSON.stringify({}), {
      status: 404,
      headers: { 'Content-Type': 'application/json' },
    });
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
    },
  });
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  window.localStorage.clear();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  delete document.documentElement.dataset.theme;
});

describe('UIF-WEB-SHELL router, auth guard, navigation, permissions, and 5 screen states', () => {
  it('AC1: Given a signed-out visitor, when a protected route loads, then the app shows /login', async () => {
    const protectedPaths = [
      '/',
      '/approvals',
      '/bots/atlas/c/conv_1',
      '/portal/billing',
      '/operator',
      '/settings',
      '/link',
    ];

    for (const initialPath of protectedPaths) {
      const stubFetch = createStubFetch({ meStatus: 401 });
      const history = createMemoryHistory({ initialEntries: [initialPath] });

      const { unmount } = render(
        <WebAppShell
          buildInfo={STUB_BUILD_INFO}
          history={history}
          queryClient={makeQueryClient()}
          apiOptions={{ fetch: stubFetch, allowCookieRefresh: false }}
        />,
      );

      expect(await screen.findByTestId('screen-login')).toBeInTheDocument();
      expect(history.location.pathname).toBe('/login');
      expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
      expect(screen.queryByTestId('shell-nav')).not.toBeInTheDocument();

      if (initialPath !== '/') {
        expect(history.location.search).toContain('redirect=');
      }

      unmount();
    }

    // Public /health remains accessible when signed out without redirecting to /login.
    const healthHistory = createMemoryHistory({ initialEntries: ['/health'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={healthHistory}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: createStubFetch({ meStatus: 401 }), allowCookieRefresh: false }}
      />,
    );
    expect(await screen.findByTestId('system-health-page')).toBeInTheDocument();
    expect(healthHistory.location.pathname).toBe('/health');
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);

    // Open-redirect protection strips external / protocol-relative / CRLF targets.
    expect(sanitizeRedirectPath('/approvals?tab=open')).toBe('/approvals?tab=open');
    expect(sanitizeRedirectPath('https://evil.example/phish')).toBeUndefined();
    expect(sanitizeRedirectPath('//evil.example/phish')).toBeUndefined();
    expect(sanitizeRedirectPath('/\\evil.example')).toBeUndefined();
    expect(sanitizeRedirectPath('/login')).toBeUndefined();
    expect(sanitizeRedirectPath('/approvals\r\nSet-Cookie: a=b')).toBeUndefined();
  });

  it('navigates all W screen routes and exercises every shell clickable (mode switcher, nav links, cmdk-open, nav toggle, theme toggle, roster-new-bot, logout)', async () => {
    const user = userEvent.setup();
    const logoutCalls: Request[] = [];
    const freshHeartbeat = new Date().toISOString();
    const stubFetch = createStubFetch({
      meStatus: 200,
      permBody: { permissions: FULL_PERMISSIONS },
      devicesBody: {
        items: [
          {
            id: 'dev_local_1',
            name: 'acme-macbook-hugod',
            kind: 'hugod',
            status: 'online',
            version: '0.1.0',
            last_seen_at: freshHeartbeat,
          },
        ],
      },
      onLogout: (req) => logoutCalls.push(req),
    });
    const history = createMemoryHistory({ initialEntries: ['/'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    expect(screen.getByTestId('nav-roster')).toHaveAttribute('aria-current', 'page');

    // Every permitted shell nav item is reachable inside its corresponding workspace mode.
    const modeForSection = (section: string) =>
      section === 'workspace'
        ? 'user'
        : section === 'portal'
          ? 'org-admin'
          : 'platform-admin';

    let currentMode = 'user';
    let inUserSettings = false;
    for (const item of SHELL_NAV_ITEMS) {
      const targetMode =
        item.id === 'audit' ? 'org-admin' : modeForSection(item.section);
      if (targetMode !== currentMode) {
        await user.click(screen.getByTestId('mode-switcher-trigger'));
        await user.click(screen.getByTestId(`mode-option-${targetMode}`));
        currentMode = targetMode;
        inUserSettings = false;
      }
      if (targetMode === 'user') {
        const needsSettings = USER_SETTINGS_NAV_IDS.has(item.id);
        if (needsSettings && !inUserSettings) {
          await user.click(screen.getByTestId('user-settings-gear'));
          inUserSettings = true;
        } else if (!needsSettings && inUserSettings) {
          await user.click(screen.getByTestId('user-settings-back'));
          inUserSettings = false;
        }
      }
      await user.click(screen.getByTestId(item.testId));
      const routeDef = WEB_SCREEN_ROUTES.find((r) => r.id === item.screenId);
      expect(routeDef).toBeDefined();
      expect(await screen.findByTestId(routeDef!.testId)).toBeInTheDocument();
      expect(screen.getByTestId(item.testId)).toHaveAttribute('aria-current', 'page');
    }

    // Command palette (`cmdk-open`) opens, filters, and navigates on click.
    await user.click(screen.getByTestId('cmdk-open'));
    expect(await screen.findByTestId('cmdk-dialog')).toBeInTheDocument();
    await user.type(screen.getByTestId('cmdk-input'), 'Approvals');
    await user.click(screen.getByTestId('cmdk-item-approvals'));
    expect(await screen.findByTestId('screen-approvals')).toBeInTheDocument();

    // Navigation drawer toggle (`shell-nav-toggle`) hides and restores navigation.
    expect(screen.getByTestId('shell-nav')).toBeInTheDocument();
    await user.click(screen.getByTestId('shell-nav-toggle'));
    expect(screen.queryByTestId('shell-nav')).not.toBeInTheDocument();
    expect(screen.getByTestId('shell-nav-toggle')).toHaveAttribute('aria-expanded', 'false');
    await user.click(screen.getByTestId('shell-nav-toggle'));
    expect(screen.getByTestId('shell-nav')).toBeInTheDocument();
    expect(screen.getByTestId('shell-nav-toggle')).toHaveAttribute('aria-expanded', 'true');

    // Theme toggle (`shell-theme-toggle`) cycles dark -> light -> high-contrast -> dark.
    const themeToggle = screen.getByTestId('shell-theme-toggle');
    expect(themeToggle).toHaveTextContent('Theme: Dark');
    expect(document.documentElement.dataset.theme).toBe('dark');
    await user.click(themeToggle);
    expect(themeToggle).toHaveTextContent('Theme: Light');
    expect(document.documentElement.dataset.theme).toBe('light');
    await user.click(themeToggle);
    expect(themeToggle).toHaveTextContent('Theme: High contrast');
    expect(document.documentElement.dataset.theme).toBe('high-contrast');
    await user.click(themeToggle);
    expect(themeToggle).toHaveTextContent('Theme: Dark');

    // Parameterized & secondary W routes resolve directly.
    const paramRoutes: Array<[string, string]> = [
      ['/bots/atlas/c/conv_42#card', 'screen-chat'],
      ['/bots/atlas/panel', 'screen-bot-panel'],
      ['/bots/new', 'screen-create-bot'],
      ['/bots/atlas/teach', 'screen-teach'],
      ['/bots/atlas/memory', 'screen-memory'],
      ['/channels/ch_eng', 'screen-channel'],
      ['/computers/box_1/live', 'screen-live-computer'],
      ['/computers/box_1/tools', 'screen-terminal-files'],
      ['/link', 'screen-link'],
      ['/admin/system/health', 'system-health-page'],
    ];

    for (const [path, expectedTestId] of paramRoutes) {
      await act(async () => {
        history.push(path);
      });
      expect(await screen.findByTestId(expectedTestId)).toBeInTheDocument();
      expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    }

    // Switch back to User Mode and verify Roster `roster-new-bot` opens `/bots/new` when a Bot Server is online.
    await user.click(screen.getByTestId('mode-switcher-trigger'));
    await user.click(screen.getByTestId('mode-option-user'));
    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('roster-new-bot').tagName).toBe('A');
    });
    await user.click(screen.getByTestId('roster-new-bot'));
    expect(await screen.findByTestId('screen-create-bot')).toBeInTheDocument();

    // Sign out (`shell-logout`) posts to /api/v1/auth/logout with Idempotency-Key and returns to /login.
    await user.click(screen.getByTestId('shell-logout'));
    expect(await screen.findByTestId('screen-login')).toBeInTheDocument();
    expect(logoutCalls).toHaveLength(1);
    expect(logoutCalls[0]?.headers.get('Idempotency-Key')).toMatch(/^logout-/);
  });

  it('hides disallowed navigation links, command palette entries, and actions strictly from getMyPermissions', async () => {
    const user = userEvent.setup();

    // 1. Viewer capability set from getMyPermissions (only eligible for User Mode; no org-admin, platform-admin, audit, billing, sso, models, bot:write, self:write).
    const viewerFetch = createStubFetch({
      meStatus: 200,
      permBody: { permissions: VIEWER_PERMISSIONS },
    });
    const viewerHistory = createMemoryHistory({ initialEntries: ['/'] });

    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={viewerHistory}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: viewerFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();

    // Permitted User Mode links visible; single-mode user has no mode switcher dropdown.
    expect(screen.getByTestId('nav-roster')).toBeInTheDocument();
    expect(screen.getByTestId('nav-approvals')).toBeInTheDocument();
    expect(screen.getByTestId('shell-mode-static')).toBeInTheDocument();
    expect(screen.queryByTestId('mode-switcher-trigger')).not.toBeInTheDocument();

    // Disallowed admin/portal links and actions hidden.
    expect(screen.queryByTestId('nav-portal-members')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-audit')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-models')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-portal-billing')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-portal-sso')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-operator')).not.toBeInTheDocument();
    expect(screen.queryByTestId('shell-nav-operator')).not.toBeInTheDocument();
    expect(screen.queryByTestId('roster-new-bot')).not.toBeInTheDocument();
    expect(screen.queryByTestId('shell-logout')).not.toBeInTheDocument();

    // Command palette omits unpermitted destinations.
    await user.click(screen.getByTestId('cmdk-open'));
    expect(await screen.findByTestId('cmdk-dialog')).toBeInTheDocument();
    expect(screen.getByTestId('cmdk-item-approvals')).toBeInTheDocument();
    expect(screen.queryByTestId('cmdk-item-portal-billing')).not.toBeInTheDocument();
    expect(screen.queryByTestId('cmdk-item-operator')).not.toBeInTheDocument();

    // Direct URL visit to a disallowed route shows shell-forbidden.
    await act(async () => {
      viewerHistory.push('/portal/billing');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();

    await act(async () => {
      viewerHistory.push('/admin/system/health');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();

    // #17: Custom screens S08 (/computers/:id/tools) and S09 (/bots/:id/teach)
    // enforce requiredPermissions via shell-forbidden when the capability is absent.
    await act(async () => {
      viewerHistory.push('/computers/01J0SEED000000000000CMP001/tools');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();

    await act(async () => {
      viewerHistory.push('/bots/01J0SEED0000000000000B0T01/teach');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    unmount();

    // 2. Operator capability set shows Operator section and hides workspace/portal sections.
    const operatorFetch = createStubFetch({
      meStatus: 200,
      permBody: { permissions: OPERATOR_PERMISSIONS },
    });
    const operatorHistory = createMemoryHistory({ initialEntries: ['/operator'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={operatorHistory}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: operatorFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-operator')).toBeInTheDocument();
    expect(screen.getByTestId('nav-operator')).toBeInTheDocument();
    expect(screen.queryByTestId('shell-nav-workspace')).not.toBeInTheDocument();
    expect(screen.queryByTestId('shell-nav-portal')).not.toBeInTheDocument();

    // #17: Operator lacks computer:read and approval:read, so S07, S10, and S03#card show shell-forbidden.
    await act(async () => {
      operatorHistory.push('/computers/01J0SEED000000000000CMP001/live');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();

    await act(async () => {
      operatorHistory.push('/approvals');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();

    await act(async () => {
      operatorHistory.push('/bots/01J0SEED0000000000000B0T01/c/01J0SEED000000000000C0NV01#card');
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();

    // 3. parsePermissions handles array-of-objects, string list, and map forms.
    const fromStrings = parsePermissions({ permissions: ['bot:read', 'audit:read'] });
    expect(fromStrings.has('bot:read')).toBe(true);
    expect(fromStrings.has('audit:read')).toBe(true);
    const fromMap = parsePermissions({ permissions: { billing: ['read', 'admin'], 'platform:read': true } });
    expect(fromMap.has('billing:read')).toBe(true);
    expect(fromMap.has('billing:admin')).toBe(true);
    expect(fromMap.has('platform:read')).toBe(true);
  });

  it('supports all five screen states (loading, empty, error, ready, offline) and PermissionGate modes', async () => {
    const user = userEvent.setup();

    // 1. Error -> Retry -> Ready flow on auth bootstrap failure.
    let meAttempts = 0;
    const flakyFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(JSON.stringify(MATCHING_FLEET_REPORT), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/me') {
        meAttempts += 1;
        if (meAttempts === 1) {
          return new Response(JSON.stringify({ title: 'Service Unavailable', status: 503 }), {
            status: 503,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(
          JSON.stringify({ id: OWNER_USER.id, email: OWNER_USER.email, name: OWNER_USER.name }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return new Response(JSON.stringify({ permissions: FULL_PERMISSIONS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    const history = createMemoryHistory({ initialEntries: ['/'] });
    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: flakyFetch }}
      />,
    );

    const retryBtn = await screen.findByTestId('shell-auth-retry');
    expect(retryBtn).toBeInTheDocument();
    await user.click(retryBtn);
    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();

    // 2. Offline event shows visible Offline status pill and offline screen state.
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    expect(await screen.findByTestId('shell-offline-pill')).toHaveTextContent('Offline');
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();

    // Returning online restores ready state.
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
      window.dispatchEvent(new Event('online'));
    });
    await waitFor(() => {
      expect(screen.queryByTestId('shell-offline-pill')).not.toBeInTheDocument();
    });

    // 3. Unknown route renders empty 404 state cleanly.
    await act(async () => {
      history.push('/does-not-exist');
    });
    expect(await screen.findByTestId('shell-not-found')).toBeInTheDocument();
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    unmount();

    // 4. Explicit loading, empty, and PermissionGate disable states.
    const bundle = createHugoApiClient({ fetch: createStubFetch({ meStatus: 200 }) });
    const auth = createAuthController({
      apiClient: bundle.client,
      tokenStore: createMemoryTokenStore(),
      initialState: {
        status: 'authenticated',
        user: OWNER_USER,
        permissions: new Set(['bot:read']),
        permissionsLoaded: true,
      },
    });
    const rosterDef = WEB_SCREEN_ROUTES.find((r) => r.id === 'S02')!;

    const blockedClick = vi.fn();
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        authController={auth}
        apiClient={bundle.client}
        queryClient={makeQueryClient()}
        history={createMemoryHistory({ initialEntries: ['/'] })}
        screens={{
          S02: () => (
            <div>
              <ShellScreenView definition={rosterDef} state="loading" />
              <ShellScreenView definition={rosterDef} state="empty" />
              <PermissionGate require={{ obj: 'bot', act: 'write' }} mode="disable">
                <button
                  type="button"
                  data-testid="disabled-by-perm"
                  onClick={blockedClick}
                >
                  Write bot
                </button>
              </PermissionGate>
            </div>
          ),
        }}
      />,
    );

    const disabledBtn = await screen.findByTestId('disabled-by-perm');
    expect(disabledBtn).toBeDisabled();
    await user.click(disabledBtn);
    expect(blockedClick).not.toHaveBeenCalled();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    expect(document.querySelector('[data-permission-denied="true"]')).toHaveAttribute(
      'aria-disabled',
      'true',
    );
  });

  it('Bugbot R1 #9: gates /portal/knowledge on knowledge:admin and /portal/browser-backends on browser_backend:admin or browser_routing:admin', async () => {
    const stubFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/api/v1/knowledge')) {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/browser/backends')) {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/browser/routing')) {
        return new Response(
          JSON.stringify({
            id: 'r1',
            scope: 'org',
            mode: 'auto',
            offline_fallback: 'queue_and_notify',
            snapshot_first: true,
            screenshot_mode: 'on_demand',
            rules: [],
            version: 1,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ status: 'ok', version: '0.1.0', services: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    const bundle = createHugoApiClient({ fetch: stubFetch });
    const memberAuth = createAuthController({
      apiClient: bundle.client,
      tokenStore: createMemoryTokenStore(),
      initialState: {
        status: 'authenticated',
        user: OWNER_USER,
        permissions: new Set([
          'knowledge:read',
          'knowledge:write',
          'browser_backend:read',
          'browser_backend:write',
          'browser_routing:read',
          'browser_routing:write',
        ]),
        permissionsLoaded: true,
      },
    });

    const kView = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        authController={memberAuth}
        apiClient={bundle.client}
        queryClient={makeQueryClient()}
        history={createMemoryHistory({ initialEntries: ['/portal/knowledge'] })}
      />,
    );
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('knowledge-layer-filter')).not.toBeInTheDocument();
    kView.unmount();

    const bView = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        authController={memberAuth}
        apiClient={bundle.client}
        queryClient={makeQueryClient()}
        history={createMemoryHistory({ initialEntries: ['/portal/browser-backends'] })}
      />,
    );
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('browser-routing-editor')).not.toBeInTheDocument();
    bView.unmount();

    const routingAdminAuth = createAuthController({
      apiClient: bundle.client,
      tokenStore: createMemoryTokenStore(),
      initialState: {
        status: 'authenticated',
        user: OWNER_USER,
        permissions: new Set(['browser_routing:read', 'browser_routing:admin']),
        permissionsLoaded: true,
      },
    });
    const allowedView = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        authController={routingAdminAuth}
        apiClient={bundle.client}
        queryClient={makeQueryClient()}
        history={createMemoryHistory({ initialEntries: ['/portal/browser-backends'] })}
      />,
    );
    expect(await screen.findByTestId('browser-routing-editor')).toBeInTheDocument();
    expect(screen.queryByTestId('shell-forbidden')).not.toBeInTheDocument();
    allowedView.unmount();
  });

  it('AC-B8/X8: ScreenGate shows loading while permissions are unresolved and enforces permissions on S46-S51 + alias routes', async () => {
    // 1. Disallowed user visiting CR-018 collab routes sees shell-forbidden instead of firing API calls
    const noCollabFetch = createStubFetch({
      meStatus: 200,
      permBody: { permissions: [{ obj: 'self', act: 'read' }] },
    });
    const deniedPaths = [
      '/settings/prompts',
      '/boards',
      '/boards/01J0SEED000000000000BRD001/topics/01J0SEED000000000000BTP001',
      '/bots/01J0SEED0000000000000B0T01/dms',
      '/settings/kv',
      '/calendar',
      '/runs/01J0SEED000000000000RVN002/prompt-pack',
      '/routines/01J0SEED000000000000RTN001/runs/ea2535336b5404f958fd58f601c50a0d',
    ];
    for (const p of deniedPaths) {
      const hist = createMemoryHistory({ initialEntries: [p] });
      const { unmount } = render(
        <WebAppShell
          buildInfo={STUB_BUILD_INFO}
          history={hist}
          queryClient={makeQueryClient()}
          apiOptions={{ fetch: noCollabFetch }}
        />,
      );
      expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
      unmount();
    }

    // 2. While permissionsLoaded is false, ScreenGate renders loading state (never shell-forbidden)
    const bundle = createHugoApiClient({ fetch: createStubFetch({ meStatus: 200 }) });
    const pendingAuth = createAuthController({
      apiClient: bundle.client,
      tokenStore: createMemoryTokenStore(),
      initialState: {
        status: 'authenticated',
        user: OWNER_USER,
        permissions: new Set<string>(),
        permissionsLoaded: false,
      },
    });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        authController={pendingAuth}
        apiClient={bundle.client}
        queryClient={makeQueryClient()}
        history={createMemoryHistory({ initialEntries: ['/boards'] })}
      />,
    );
    expect(await screen.findByTestId('screen-boards')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.queryByTestId('shell-forbidden')).not.toBeInTheDocument();
  });
});
