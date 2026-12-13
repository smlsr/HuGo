import { describe, expect, it, vi, afterEach } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createApiClient } from '@hugo/api-client-ts';
import { createMemoryHistory } from '@tanstack/react-router';
import { ApiClientProvider } from '../../app/api';
import { AuthProvider, createAuthController } from '../../app/auth';
import { WebAppShell } from '../../app/router';
import { IntegrationsScreen } from './route';
import type {
  IntegrationDiscoverResponse,
  IntegrationDomainPolicy,
  IntegrationTemplate,
} from './queries';

const SAMPLE_TEMPLATES: IntegrationTemplate[] = [
  {
    id: 'github',
    vendor_name: 'GitHub',
    category: 'developer',
    connector_kind: 'mcp',
    domains: ['github.com'],
    default_transport: 'http',
    default_url: 'https://api.githubcopilot.com/mcp/',
    default_runs_on: 'cloud',
    auth_method: 'oauth2',
    oauth_scopes: ['repo', 'read:user'],
    trust_tier: 'official',
    summary: 'Official GitHub MCP server for repos, PRs, and issues.',
  },
  {
    id: 'linear',
    vendor_name: 'Linear',
    category: 'developer',
    connector_kind: 'mcp',
    domains: ['linear.app'],
    default_transport: 'http',
    default_url: 'https://mcp.linear.app/sse',
    default_runs_on: 'cloud',
    auth_method: 'oauth2',
    trust_tier: 'official',
    summary: 'Issue tracking and sprint cycles over MCP.',
  },
];

const SAMPLE_POLICIES: IntegrationDomainPolicy[] = [
  {
    id: 'pol-1',
    domain: 'portal.acme.test',
    routing_mode: 'force_browser',
    reason: 'Always use authenticated browser session',
  },
];

const SAMPLE_DISCOVERY: IntegrationDiscoverResponse = {
  domain: 'github.com',
  routing_mode: 'ask_on_discover',
  auto_install: false,
  items: [
    {
      id: 'cand-gh-1',
      domain: 'github.com',
      connector_kind: 'mcp',
      endpoint_url: 'https://api.githubcopilot.com/mcp/',
      trust_tier: 'official',
      status: 'discovered',
    },
  ],
};

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderIntegrations({
  fetchImpl,
  permissions = [
    'integration_policy:read',
    'integration_policy:write',
    'integration_policy:admin',
    'mcp_server:write',
  ],
}: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly string[];
}) {
  const apiClient = createApiClient({
    baseUrl: 'http://localhost',
    fetch: fetchImpl,
  });
  const auth = createAuthController({
    initialState: {
      status: 'authenticated',
      user: { id: 'u1', email: 'owner@acme.test', accountId: 'acme' },
      permissions: new Set(permissions),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={apiClient}>
        <AuthProvider controller={auth} autoLoad={false}>
          <IntegrationsScreen />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('S37 Integrations Hub (CAP-INTEGRATIONS-WEB)', () => {
  it('AC1: renders loading, empty, error, ready, and offline states', async () => {
    let resolveTop20!: (resp: Response) => void;
    const pendingTop20 = new Promise<Response>((resolve) => {
      resolveTop20 = resolve;
    });
    const loadingView = renderIntegrations({
      fetchImpl: (req) => {
        if (new URL(req.url).pathname === '/api/v1/integrations/top20') {
          return pendingTop20;
        }
        return Promise.resolve(jsonResponse({ items: [] }));
      },
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    resolveTop20(jsonResponse({ items: [] }));
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    loadingView.unmount();

    const errView = renderIntegrations({
      fetchImpl: async () => jsonResponse({ detail: 'Catalog service down' }, 503),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errView.unmount();

    vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false);
    const offlineView = renderIntegrations({
      fetchImpl: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/integrations/top20') return jsonResponse({ items: SAMPLE_TEMPLATES });
        return jsonResponse({ items: [] });
      },
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
    offlineView.unmount();
  });

  it('AC2: supports Top-20 guided connect with OAuth, domain discovery consent, and Force-Browser policies', async () => {
    const user = userEvent.setup();
    let oauthStarted = false;
    const recordedDecisions: string[] = [];
    const savedPolicies: Array<{ domain: string; routing_mode: string }> = [];

    renderIntegrations({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/integrations/top20') {
          return jsonResponse({ items: SAMPLE_TEMPLATES });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/integrations/directory') {
          return jsonResponse({ items: [] });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/integrations/domain-policies') {
          return jsonResponse({ items: SAMPLE_POLICIES });
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/mcp/servers') {
          return jsonResponse(
            {
              id: 'srv-gh-1',
              name: 'github',
              transport: 'http',
              runs_on: 'cloud',
              scope: 'account',
              enabled: true,
              sampling: false,
            },
            201,
          );
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/mcp/servers/srv-gh-1/oauth/start') {
          oauthStarted = true;
          return jsonResponse({
            server_id: 'srv-gh-1',
            authorization_url: 'https://github.com/login/oauth/authorize?state=abc',
            state: 'abc',
            redirect_uri: 'https://hugo.localtest.me/api/v1/mcp/oauth/callback',
            callback_mode: 'cloud',
            expires_at: '2026-12-12T16:00:00Z',
          });
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/integrations/discover') {
          return jsonResponse(SAMPLE_DISCOVERY);
        }
        if (req.method === 'POST' && url.pathname.endsWith(':decide')) {
          const body = (await req.json()) as { decision: string };
          recordedDecisions.push(body.decision);
          return jsonResponse({
            integration: {
              ...SAMPLE_DISCOVERY.items[0],
              status: body.decision === 'approve' ? 'approved' : 'denied',
            },
            policy:
              body.decision === 'deny_and_force_browser'
                ? {
                    id: 'pol-gh',
                    domain: 'github.com',
                    routing_mode: 'force_browser',
                  }
                : undefined,
          });
        }
        if (req.method === 'PUT' && url.pathname === '/api/v1/integrations/domain-policies') {
          const body = (await req.json()) as { domain: string; routing_mode: string };
          savedPolicies.push(body);
          return jsonResponse({
            id: 'pol-saved',
            domain: body.domain,
            routing_mode: body.routing_mode,
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('integration-top20-card-github')).toBeInTheDocument();
    });

    // Connect GitHub Top-20 card
    await user.click(screen.getByTestId('integration-connect-btn-github'));
    await user.click(screen.getByTestId('integration-top20-connect'));
    await waitFor(() => expect(oauthStarted).toBe(true));
    expect(screen.getByTestId('integration-connect-result')).toHaveTextContent('OAuth PKCE ready');
    await user.click(screen.getByRole('button', { name: 'Close' }));

    // Discover domain -> explicit consent approve and force-browser controls
    await user.type(screen.getByTestId('integration-discover-input'), 'github.com');
    await user.click(screen.getByTestId('integration-discover-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('integration-consent-approve-cand-gh-1')).toBeInTheDocument();
    });
    await user.click(screen.getByTestId('integration-consent-approve-cand-gh-1'));
    await waitFor(() => expect(recordedDecisions).toContain('approve'));

    await user.click(screen.getByTestId('integration-consent-force-browser-github.com'));
    await waitFor(() => expect(recordedDecisions).toContain('deny_and_force_browser'));

    // Update existing domain routing policy mode
    await user.selectOptions(
      screen.getByTestId('integration-policy-mode-portal.acme.test'),
      'digital_preferred',
    );
    await waitFor(() =>
      expect(savedPolicies).toContainEqual(
        expect.objectContaining({
          domain: 'portal.acme.test',
          routing_mode: 'digital_preferred',
        }),
      ),
    );

    // Quick add Force-Browser policy
    await user.type(screen.getByTestId('integration-policy-domain-input'), 'erp.acme.test');
    await user.click(screen.getByTestId('integration-policy-force-browser'));
    await waitFor(() =>
      expect(savedPolicies).toContainEqual(
        expect.objectContaining({
          domain: 'erp.acme.test',
          routing_mode: 'force_browser',
        }),
      ),
    );
  });

  it('AC3: gates discovery, connect, and policy mutations via getMyPermissions', async () => {
    renderIntegrations({
      permissions: ['integration_policy:read'],
      fetchImpl: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/integrations/top20') return jsonResponse({ items: SAMPLE_TEMPLATES });
        if (path === '/api/v1/integrations/domain-policies') {
          return jsonResponse({ items: SAMPLE_POLICIES });
        }
        return jsonResponse({ items: [] });
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('integration-top20-card-github')).toBeInTheDocument();
    });

    expect(screen.queryByTestId('integration-connect-btn-github')).not.toBeInTheDocument();
    expect(screen.queryByTestId('integration-discover-btn')).not.toBeInTheDocument();
    expect(screen.queryByTestId('integration-policy-force-browser')).not.toBeInTheDocument();
    expect(screen.getByTestId('integration-policy-mode-portal.acme.test')).toBeDisabled();
  });

  it('AC4: mounts cleanly at /integrations inside WebAppShell with nav-integrations link', async () => {
    const apiClient = createApiClient({
      baseUrl: 'http://localhost',
      fetch: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/integrations/top20') return jsonResponse({ items: SAMPLE_TEMPLATES });
        if (path === '/api/v1/integrations/domain-policies') {
          return jsonResponse({ items: SAMPLE_POLICIES });
        }
        if (path === '/api/v1/integrations/directory') return jsonResponse({ items: [] });
        return jsonResponse({ status: 'ok', version: '0.1.0', services: [] });
      },
    });
    const auth = createAuthController({
      initialState: {
        status: 'authenticated',
        user: { id: 'u1', email: 'owner@acme.test', accountId: 'acme' },
        permissions: new Set(['integration_policy:read', 'integration_policy:admin']),
        permissionsLoaded: true,
      },
    });
    render(
      <WebAppShell
        apiClient={apiClient}
        authController={auth}
        history={createMemoryHistory({ initialEntries: ['/integrations'] })}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId('screen-integrations')).toBeInTheDocument();
      expect(screen.getByTestId('nav-integrations')).toBeInTheDocument();
    });
  });

  it('AC5: defaults vault secret refs without slashes, retries OAuth on existing serverId, and clears approved_connectors on force_browser', async () => {
    const user = userEvent.setup();
    const createdPayloads: Array<Record<string, unknown>> = [];
    let oauthAttempts = 0;
    const savedPolicyBodies: Array<Record<string, unknown>> = [];

    const templatesWithSecrets: IntegrationTemplate[] = [
      {
        ...SAMPLE_TEMPLATES[0]!,
        required_env_keys: ['GITHUB_TOKEN'],
        required_header_keys: ['X-API-Key'],
      },
    ];
    const richPolicies: IntegrationDomainPolicy[] = [
      {
        id: 'pol-rich',
        bot_id: '01J0SEED0000000000000B0T01',
        domain: 'crm.acme.test',
        routing_mode: 'digital_preferred',
        approved_connectors: ['conn-1'],
        denied_connectors: ['bad-conn'],
        reason: 'Prefer official CRM API',
      },
    ];

    renderIntegrations({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/integrations/top20') {
          return jsonResponse({ items: templatesWithSecrets });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/integrations/directory') {
          return jsonResponse({ items: [] });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/integrations/domain-policies') {
          return jsonResponse({ items: richPolicies });
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/mcp/servers') {
          createdPayloads.push((await req.json()) as Record<string, unknown>);
          return jsonResponse(
            {
              id: 'srv-retry-1',
              name: 'github',
              transport: 'http',
              runs_on: 'cloud',
              scope: 'account',
              enabled: true,
              sampling: false,
            },
            201,
          );
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/mcp/servers/srv-retry-1/oauth/start') {
          oauthAttempts += 1;
          if (oauthAttempts === 1) {
            return jsonResponse({ detail: 'OAuth provider temporarily unavailable' }, 503);
          }
          return jsonResponse({
            server_id: 'srv-retry-1',
            authorization_url: 'https://github.com/login/oauth/authorize?state=retry-ok',
            state: 'retry-ok',
            redirect_uri: 'https://hugo.localtest.me/api/v1/mcp/oauth/callback',
            callback_mode: 'cloud',
            expires_at: '2026-12-12T16:00:00Z',
          });
        }
        if (req.method === 'PUT' && url.pathname === '/api/v1/integrations/domain-policies') {
          const body = (await req.json()) as Record<string, unknown>;
          savedPolicyBodies.push(body);
          return jsonResponse({ id: body.id ?? 'pol-rich', ...body });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('integration-connect-btn-github')).toBeInTheDocument();
    });

    // Connect drawer pre-fills slash-free vault refs, surfaces OAuth failure, and retries OAuth on existing serverId
    await user.click(screen.getByTestId('integration-connect-btn-github'));
    await user.click(screen.getByTestId('integration-top20-connect'));
    await waitFor(() => {
      expect(screen.getByTestId('integration-connect-oauth-error')).toHaveTextContent(
        'OAuth provider temporarily unavailable',
      );
    });
    expect(createdPayloads).toHaveLength(1);
    expect(createdPayloads[0]?.env_refs).toEqual({ GITHUB_TOKEN: 'vault:github_github_token' });
    expect(createdPayloads[0]?.header_refs).toEqual({ 'X-API-Key': 'vault:github_x-api-key' });

    await user.click(screen.getByTestId('integration-connect-oauth-retry'));
    await waitFor(() => {
      expect(screen.getByTestId('integration-connect-oauth-link')).toHaveAttribute(
        'href',
        'https://github.com/login/oauth/authorize?state=retry-ok',
      );
    });
    expect(createdPayloads).toHaveLength(1);
    expect(oauthAttempts).toBe(2);

    // Editing a form field clears connectResult so submitting sends updated values
    const nameInput = screen.getByTestId('integration-connect-name');
    await user.clear(nameInput);
    await user.type(nameInput, 'github-prod');
    expect(screen.queryByTestId('integration-connect-result')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('integration-top20-connect'));
    await waitFor(() => expect(createdPayloads).toHaveLength(2));
    expect(createdPayloads[1]?.name).toBe('github-prod');
    await user.click(screen.getByRole('button', { name: 'Close' }));

    // Switching policy to ask_on_discover preserves id, bot_id, approved_connectors, denied_connectors, reason
    await user.selectOptions(
      screen.getByTestId('integration-policy-mode-crm.acme.test'),
      'ask_on_discover',
    );
    await waitFor(() => expect(savedPolicyBodies).toHaveLength(1));
    expect(savedPolicyBodies[0]).toMatchObject({
      id: 'pol-rich',
      bot_id: '01J0SEED0000000000000B0T01',
      domain: 'crm.acme.test',
      routing_mode: 'ask_on_discover',
      approved_connectors: ['conn-1'],
      denied_connectors: ['bad-conn'],
      reason: 'Prefer official CRM API',
    });

    // Switching to force_browser clears approved_connectors: [] to satisfy validateConnectorPolicyLists
    await user.selectOptions(
      screen.getByTestId('integration-policy-mode-crm.acme.test'),
      'force_browser',
    );
    await waitFor(() => expect(savedPolicyBodies).toHaveLength(2));
    expect(savedPolicyBodies[1]).toMatchObject({
      id: 'pol-rich',
      bot_id: '01J0SEED0000000000000B0T01',
      domain: 'crm.acme.test',
      routing_mode: 'force_browser',
      approved_connectors: [],
      denied_connectors: ['bad-conn'],
      reason: 'Prefer official CRM API',
    });
  });
});
