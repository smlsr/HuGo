// Tests for WEB-MCP-SERVERS (S14: MCP Servers + CR-009 Domain Routing Override)
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import { McpServersRoute, sanitizeHttpUrl } from './route';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  });
}

const OWNER_PERMS = [
  { obj: 'mcp_server', act: 'read' },
  { obj: 'mcp_server', act: 'write' },
  { obj: 'integration_policy', act: 'read' },
  { obj: 'integration_policy', act: 'admin' },
];

const VIEWER_PERMS = [{ obj: 'mcp_server', act: 'read' }];

function renderMcp(
  fetchImpl: typeof fetch,
  permissions: Array<{ obj: string; act: string }> = OWNER_PERMS,
  onOpenAuthUrl?: (url: string) => void,
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });

  const { client, tokenStore } = createHugoApiClient({
    baseUrl: 'https://hugo.localtest.me',
    fetch: fetchImpl,
    allowCookieRefresh: false,
  });

  const authController = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        accountId: 'acc_acme',
      },
      permissions: toPermissionSet(permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={authController}>
          <McpServersRoute onOpenAuthUrl={onOpenAuthUrl} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('WEB-MCP-SERVERS S14 MCP Servers', () => {
  it('AC1 & AC4 & AC6: exercises mcp-paste-add, mcp-test, mcp-signin, mcp-tool-policy, mcp-toggle, and CR-009 mcp-deny-force-browser + mcp-open-integrations-hub', async () => {
    const user = userEvent.setup();
    const idempotencyKeys: string[] = [];
    const openedAuthUrls: string[] = [];

    let servers: Array<Record<string, unknown>> = [
      {
        id: 'mcp_fixture',
        name: 'fixture',
        transport: 'streamable-http',
        url: 'https://portal.acme.test/mcp',
        runs_on: 'cloud',
        enabled: true,
        health: 'healthy',
        version: 1,
      },
    ];
    let tools: Array<Record<string, unknown>> = [
      { name: 'echo', description: 'Echo input text.', policy: 'allow', read_only: true },
      { name: 'send_note', description: 'Send external note.', policy: 'ask', destructive: true },
    ];
    let domainPolicies: Array<Record<string, unknown>> = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      const idem = req.headers.get('Idempotency-Key');
      if (idem) idempotencyKeys.push(idem);

      if (url.pathname === '/api/v1/mcp/servers' && method === 'GET') {
        return jsonResponse({ items: servers });
      }
      if (url.pathname === '/api/v1/mcp/parse' && method === 'POST') {
        return jsonResponse({
          kind: 'url',
          drafts: [
            {
              name: 'crm-mcp',
              transport: 'streamable-http',
              url: 'https://crm.acme.test/mcp',
              runs_on: 'cloud',
              missing_fields: ['header:Authorization'],
              warnings: ['Requires OAuth sign-in after adding.'],
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/mcp/servers' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        const created = { id: 'mcp_crm', version: 1, health: 'auth_required', ...body };
        servers = [...servers, created];
        return jsonResponse(created);
      }
      if (url.pathname === '/api/v1/mcp/servers/mcp_fixture/tools' && method === 'GET') {
        return jsonResponse({ items: tools });
      }
      if (url.pathname === '/api/v1/mcp/servers/mcp_crm/tools' && method === 'GET') {
        return jsonResponse({ items: tools });
      }
      if (url.pathname.endsWith('/test') && method === 'POST') {
        return jsonResponse({
          server_id: 'mcp_fixture',
          ok: true,
          health: 'healthy',
          latency_ms: 42,
          tool_count: 2,
          tools,
        });
      }
      if (url.pathname.endsWith('/oauth/start') && method === 'POST') {
        return jsonResponse({
          server_id: 'mcp_fixture',
          authorization_url: 'https://auth.acme.test/oauth/authorize?state=xyz',
          state: 'xyz',
          redirect_uri: 'https://hugo.localtest.me/api/v1/mcp/oauth/callback',
          callback_mode: 'cloud',
          expires_at: '2026-12-12T05:00:00Z',
        });
      }
      if (url.pathname.includes('/tools/') && url.pathname.endsWith('/policy') && method === 'PUT') {
        const toolName = url.pathname.split('/')[7]!;
        const body = (await req.json()) as { policy: string };
        tools = tools.map((t) => (t.name === toolName ? { ...t, policy: body.policy } : t));
        return jsonResponse(tools.find((t) => t.name === toolName));
      }
      if (url.pathname.match(/^\/api\/v1\/mcp\/servers\/[^/]+$/) && method === 'PATCH') {
        const id = url.pathname.split('/').pop()!;
        const body = (await req.json()) as Record<string, unknown>;
        servers = servers.map((s) =>
          s.id === id ? { ...s, ...body, version: Number(s.version ?? 1) + 1 } : s,
        );
        return jsonResponse(servers.find((s) => s.id === id));
      }
      if (url.pathname === '/api/v1/integrations/domain-policies' && method === 'GET') {
        return jsonResponse({ items: domainPolicies });
      }
      if (url.pathname === '/api/v1/integrations/domain-policies' && method === 'PUT') {
        const body = (await req.json()) as Record<string, unknown>;
        const record = { id: 'pol_1', ...body };
        domainPolicies = [record];
        return jsonResponse(record);
      }
      return jsonResponse({}, 404);
    });

    renderMcp(fetchMock as unknown as typeof fetch, OWNER_PERMS, (u) => openedAuthUrls.push(u));

    expect(await screen.findByTestId('screen-mcp')).toBeInTheDocument();
    expect(screen.getByTestId('screen-mcp-servers')).toBeInTheDocument();
    expect(screen.getByTestId('mcp-open-integrations-hub')).toHaveAttribute('href', '/integrations');

    // 1. mcp-test -> Connected: 2 tools
    await user.click(await screen.findByTestId('mcp-test'));
    expect(await screen.findByTestId('mcp-test-result')).toHaveTextContent('Connected: 2 tools');

    // 2. mcp-signin -> starts OAuth flow and shows authorization URL
    await user.click(screen.getByTestId('mcp-signin'));
    expect(await screen.findByTestId('mcp-signin-banner')).toBeInTheDocument();
    expect(openedAuthUrls).toEqual(['https://auth.acme.test/oauth/authorize?state=xyz']);

    // 3. mcp-tool-policy -> saves per-tool policy
    const policySelect = await screen.findByTestId('mcp-tool-policy');
    await user.selectOptions(policySelect, 'block');
    expect(await screen.findByText(/Policy saved: echo → block/)).toBeInTheDocument();

    // 4. mcp-toggle -> disables server
    await user.click(screen.getByTestId('mcp-toggle'));
    expect(await screen.findByText(/Disabled MCP server "fixture"/)).toBeInTheDocument();

    // 5. CR-009 mcp-deny-force-browser -> calls putDomainRoutingPolicy with force_browser
    await user.click(screen.getByTestId('mcp-deny-force-browser'));
    expect(
      await screen.findByText(/Browser MCP mode enabled for portal.acme.test/),
    ).toBeInTheDocument();

    // 6. mcp-paste-add -> parses paste, highlights missing_fields, saves server
    await user.type(screen.getByTestId('mcp-paste-input'), 'https://crm.acme.test/mcp');
    await user.click(screen.getByTestId('mcp-paste-add'));
    expect(await screen.findByTestId('mcp-missing-fields')).toHaveTextContent('header:Authorization');
    await user.click(screen.getByTestId('mcp-draft-save'));
    expect(await within(screen.getByTestId('mcp-servers-list')).findByText('crm-mcp')).toBeInTheDocument();

    expect(idempotencyKeys.length).toBeGreaterThanOrEqual(6);
  });

  it('AC2: hides mcp_server:write and integration_policy:admin controls for viewer', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/mcp/servers') {
        return jsonResponse({
          items: [{ id: 'mcp_1', name: 'fixture', enabled: true, health: 'healthy' }],
        });
      }
      if (url.pathname === '/api/v1/mcp/servers/mcp_1/tools') {
        return jsonResponse({ items: [{ name: 'echo', policy: 'allow' }] });
      }
      return jsonResponse({}, 404);
    });

    renderMcp(fetchMock as unknown as typeof fetch, VIEWER_PERMS);

    expect(await screen.findByText('fixture')).toBeInTheDocument();
    expect(screen.queryByTestId('mcp-paste-add')).not.toBeInTheDocument();
    expect(screen.queryByTestId('mcp-test')).not.toBeInTheDocument();
    expect(screen.queryByTestId('mcp-signin')).not.toBeInTheDocument();
    expect(screen.queryByTestId('mcp-toggle')).not.toBeInTheDocument();
    expect(screen.queryByTestId('mcp-tool-policy')).not.toBeInTheDocument();
    expect(screen.queryByTestId('mcp-deny-force-browser')).not.toBeInTheDocument();
  });

  it('AC3: renders empty, 403 error with Retry, and 503 offline states cleanly', async () => {
    const emptyFetch = vi.fn(async () => jsonResponse({ items: [] }));
    const emptyView = renderMcp(emptyFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(emptyView.container.querySelector('[data-state="empty"]')).not.toBeNull();
    });
    cleanup();

    let attempts = 0;
    const errorFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/mcp/servers') {
        attempts += 1;
        return jsonResponse({ detail: 'Forbidden: mcp_server:read required.' }, 403);
      }
      return jsonResponse({ items: [] });
    });
    const user = userEvent.setup();
    const errView = renderMcp(errorFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(errView.container.querySelector('[data-state="error"]')).not.toBeNull();
    });
    await user.click(screen.getByTestId('mcp-retry'));
    await waitFor(() => expect(attempts).toBeGreaterThanOrEqual(2));
    cleanup();

    const offlineFetch = vi.fn(async () =>
      jsonResponse({ code: 'bot_offline', detail: 'Bot device offline.' }, 503),
    );
    const offlineView = renderMcp(offlineFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(offlineView.container.querySelector('[data-state="offline"]')).not.toBeNull();
    });
  });

  it('Bugbot R1 #11-#14: uses SPA navigation for hub link, reads domain policies with integration_policy:read, avoids fake domain fallback for stdio, and rejects non-HTTP OAuth URLs', async () => {
    const user = userEvent.setup();
    const openedUrls: string[] = [];
    let domainPolicyGetCalled = false;

    expect(sanitizeHttpUrl('https://auth.acme.test/oauth?a=1')).toBe(
      'https://auth.acme.test/oauth?a=1',
    );
    expect(sanitizeHttpUrl('javascript:alert(1)')).toBeNull();
    expect(sanitizeHttpUrl('data:text/html,<script>alert(1)</script>')).toBeNull();

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/mcp/servers' && method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: 'mcp_http',
              name: 'crm-http',
              transport: 'streamable-http',
              url: 'https://custom.acme.test/mcp',
              runs_on: 'cloud',
              enabled: true,
              health: 'healthy',
            },
            {
              id: 'mcp_stdio',
              name: 'local-stdio',
              transport: 'stdio',
              command: 'npx mcp-local',
              runs_on: 'companion',
              enabled: true,
              health: 'healthy',
            },
          ],
        });
      }
      if (url.pathname.match(/^\/api\/v1\/mcp\/servers\/(mcp_http|mcp_stdio)\/tools$/) && method === 'GET') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname.endsWith('/oauth/start') && method === 'POST') {
        return jsonResponse({
          server_id: 'mcp_http',
          authorization_url: 'javascript:alert(document.domain)',
          state: 'bad',
        });
      }
      if (url.pathname === '/api/v1/integrations/domain-policies' && method === 'GET') {
        domainPolicyGetCalled = true;
        return jsonResponse({
          items: [{ id: 'pol_1', domain: 'custom.acme.test', routing_mode: 'force_browser' }],
        });
      }
      return jsonResponse({}, 404);
    });

    // #12: Read-only integration_policy:read user fetches policies, sees Force Browser badge, and has domain input disabled
    const readOnlyPerms = [
      { obj: 'mcp_server', act: 'read' },
      { obj: 'integration_policy', act: 'read' },
    ];
    renderMcp(fetchMock as unknown as typeof fetch, readOnlyPerms);
    expect(await screen.findByText('crm-http')).toBeInTheDocument();
    await waitFor(() => expect(domainPolicyGetCalled).toBe(true));
    expect(screen.getByTestId('mcp-domain-routing-card')).toHaveTextContent('Force Browser');
    expect(screen.getByTestId('mcp-domain-input')).toBeDisabled();
    cleanup();

    // #11, #13, #14 with owner permissions
    const pushStateSpy = vi.spyOn(window.history, 'pushState');
    renderMcp(fetchMock as unknown as typeof fetch, OWNER_PERMS, (u) => openedUrls.push(u));
    expect(await screen.findByText('crm-http')).toBeInTheDocument();

    // #11: Clicking Integrations Hub uses SPA navigation (pushState fallback outside RouterProvider)
    await user.click(screen.getByTestId('mcp-open-integrations-hub'));
    expect(pushStateSpy).toHaveBeenCalledWith(null, '', '/integrations');

    // #13: Selecting stdio server (no URL) hides domain routing override card instead of falling back to portal.acme.test
    expect(screen.getByTestId('mcp-domain-routing-card')).toBeInTheDocument();
    await user.click(screen.getByText('local-stdio'));
    expect(screen.queryByTestId('mcp-domain-routing-card')).not.toBeInTheDocument();

    // #14: Malicious javascript: OAuth URL is blocked
    await user.click(screen.getByTestId('mcp-signin'));
    expect(await screen.findByTestId('mcp-action-error')).toHaveTextContent(/unsupported scheme/i);
    expect(openedUrls).toHaveLength(0);
    expect(screen.queryByTestId('mcp-oauth-link')).not.toBeInTheDocument();
  });
});
