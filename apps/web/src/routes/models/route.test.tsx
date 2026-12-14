import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import type { components } from '@hugo/api-client-ts';
import { WebAppShell } from '../../app/router';
import type { UiBuildInfo } from '../../lib/buildinfo';

type InferenceModel = components['schemas']['InferenceModel'];
type ApiKey = components['schemas']['ApiKey'];
type Credential = components['schemas']['Credential'];

const STUB_BUILD_INFO: UiBuildInfo = {
  version: '0.1.0.10.abc1234',
  baseVersion: '0.1.0',
  build: '10',
  commit: 'abc1234',
  shortHash: 'abc1234',
  buildDate: '2026-12-12T00:00:00Z',
};

const OWNER_PERMISSIONS = [
  'inference:use',
  'billing:read',
  'api_key:admin',
  'credential:read',
  'credential:write',
  'credential:admin',
  'model_profile:read',
  'model_policy:read',
  'self:read',
  'self:write',
];

const VIEWER_PERMISSIONS = ['model_policy:read', 'model_profile:read', 'self:read', 'self:write'];

const SAMPLE_MODELS: InferenceModel[] = [
  {
    id: 'anthropic/claude-sonnet-4-5',
    display_name: 'Claude Sonnet 4.5',
    provider: 'anthropic',
    context_window: 200000,
    vision: true,
    tool_calls: true,
    structured_outputs: true,
    reasoning_effort: true,
    input_per_mtok_micros: 3_000_000,
    output_per_mtok_micros: 15_000_000,
    cost_tier: 'standard',
    router_eligible: true,
    enabled: true,
  },
  {
    id: 'xai/grok-4',
    display_name: 'Grok 4',
    provider: 'xai',
    context_window: 256000,
    vision: true,
    tool_calls: true,
    structured_outputs: true,
    reasoning_effort: true,
    input_per_mtok_micros: 3_000_000,
    output_per_mtok_micros: 15_000_000,
    cost_tier: 'flagship',
    router_eligible: true,
    enabled: true,
  },
  {
    id: 'google/gemini-2.5-pro',
    display_name: 'Gemini 2.5 Pro',
    provider: 'google',
    context_window: 2_000_000,
    vision: true,
    tool_calls: true,
    structured_outputs: true,
    reasoning_effort: false,
    input_per_mtok_micros: 1_250_000,
    output_per_mtok_micros: 10_000_000,
    cost_tier: 'standard',
    router_eligible: true,
    enabled: true,
  },
];

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: status === 204 ? {} : { 'Content-Type': 'application/json' },
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function renderModels(options: {
  fetch: (input: Request) => Promise<Response>;
  permissions?: string[];
  email?: string;
}) {
  const history = createMemoryHistory({ initialEntries: ['/models'] });
  const perms = options.permissions ?? OWNER_PERMISSIONS;
  const email = options.email ?? 'owner@acme.test';

  const wrappedFetch = async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return jsonResponse({ version: STUB_BUILD_INFO.version, status: 'ok', services: [] });
    }
    if (url.pathname === '/api/v1/me') {
      return jsonResponse({ id: 'usr_1', email, name: 'Test User' });
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return jsonResponse({ permissions: perms });
    }
    if (url.pathname === '/api/v1/me/workspace-capabilities') {
      return jsonResponse({ status: 'ok' });
    }
    return options.fetch(input);
  };

  return {
    history,
    ...render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: wrappedFetch, allowCookieRefresh: false }}
      />,
    ),
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
});

describe('WEB-MODELS (S17) /models', () => {
  it('AC1 & AC5: connects xAI engine key (creates then rotates on update without echoing secret), filters credentials by scope=account exact name, switches Google Gemini backend mode, filters xAI Grok catalog, and links to /models/profiles', async () => {
    const user = userEvent.setup();
    let credentials: Credential[] = [
      {
        id: 'cred_user_unrelated',
        scope: 'user',
        name: 'my-openai-personal-token',
        kind: 'api_token',
        site_patterns: [],
        key_version: 'v1',
        allowed_tools: [],
        allowed_bot_ids: [],
        created_by: 'usr_1',
        version: 1,
        created_at: '2026-12-12T10:00:00Z',
      },
      {
        id: 'cred_account_substring',
        scope: 'account',
        name: 'xai-webhook-secret',
        kind: 'api_token',
        site_patterns: [],
        key_version: 'v1',
        allowed_tools: [],
        allowed_bot_ids: [],
        created_by: 'usr_1',
        version: 1,
        created_at: '2026-12-12T10:00:00Z',
      },
    ];
    let capturedPayload: Record<string, unknown> = {};
    let capturedRotateBody: Record<string, unknown> | null = null;
    let capturedCredentialsScope: string | null = null;

    renderModels({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();

        if (url.pathname === '/api/v1/inference/models' && method === 'GET') {
          return jsonResponse({ items: SAMPLE_MODELS });
        }
        if (url.pathname === '/api/v1/billing/balance' && method === 'GET') {
          return jsonResponse({ balance_usd: 42.5, currency: 'USD' });
        }
        if (url.pathname === '/api/v1/api-keys' && method === 'GET') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/credentials' && method === 'GET') {
          capturedCredentialsScope = url.searchParams.get('scope');
          return jsonResponse({ items: credentials });
        }
        if (url.pathname === '/api/v1/credentials' && method === 'POST') {
          capturedPayload = (await input.json()) as Record<string, unknown>;
          const created: Credential = {
            id: 'cred_xai_1',
            scope: 'account',
            name: String(capturedPayload.name ?? 'engine:xai'),
            kind: 'api_token',
            site_patterns: [],
            key_version: 'v1',
            allowed_tools: [],
            allowed_bot_ids: [],
            created_by: 'usr_1',
            version: 1,
            created_at: '2026-12-12T12:00:00Z',
          };
          credentials = [created, ...credentials];
          return jsonResponse(created, 201);
        }
        if (url.pathname === '/api/v1/credentials/cred_xai_1/rotate' && method === 'POST') {
          capturedRotateBody = (await input.json()) as Record<string, unknown>;
          const rotated: Credential = {
            ...credentials.find((c) => c.id === 'cred_xai_1')!,
            version: 2,
          };
          credentials = credentials.map((c) => (c.id === 'cred_xai_1' ? rotated : c));
          return jsonResponse(rotated, 200);
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByTestId('screen-models')).toBeInTheDocument();
    expect(await screen.findByTestId('models-balance-card')).toHaveTextContent('$42.50 USD');
    expect(screen.getByTestId('models-policy-banner')).toHaveTextContent('cloud:');
    expect(screen.getByTestId('models-profiles-tab')).toHaveAttribute('href', '/models/profiles');

    // Finding 12: scope=account queried and unrelated user/substring credentials do not mark engines connected.
    await waitFor(() => {
      expect(capturedCredentialsScope).toBe('account');
    });
    expect(screen.getByTestId('engine-status-openai')).toHaveTextContent('Not connected');
    expect(screen.getByTestId('engine-status-xai')).toHaveTextContent('Not connected');

    // AC1: engine-add-key connects xAI with XAI_API_KEY via POST /api/v1/credentials.
    await user.click(screen.getByTestId('engine-add-key'));
    expect(await screen.findByTestId('engine-add-key-dialog')).toBeInTheDocument();
    await user.selectOptions(screen.getByTestId('engine-provider-select'), 'xai');
    await user.type(screen.getByTestId('engine-key-input'), 'xai-super-secret-value');
    await user.click(screen.getByTestId('engine-save-key'));

    await waitFor(() => {
      expect(screen.getByTestId('engine-status-xai')).toHaveTextContent('Connected');
    });
    expect(screen.getByTestId('engine-connected-notice')).toHaveTextContent(
      'xAI (Grok) engine connected.',
    );
    // Secret must never appear in the rendered DOM after save.
    expect(document.body.textContent).not.toContain('xai-super-secret-value');
    expect((capturedPayload.payload as Record<string, string>).XAI_API_KEY).toBe(
      'xai-super-secret-value',
    );

    // Finding 8: updating an already-connected engine rotates via POST /api/v1/credentials/{id}/rotate with strict schema.
    await user.click(screen.getByTestId('engine-connect-xai'));
    await user.type(await screen.findByTestId('engine-key-input'), 'xai-rotated-secret-value');
    await user.click(screen.getByTestId('engine-save-key'));
    await waitFor(() => {
      expect(screen.getByTestId('engine-connected-notice')).toHaveTextContent(
        'xAI (Grok) engine key rotated.',
      );
    });
    expect(capturedRotateBody).toEqual({
      expected_version: 1,
      payload: {
        XAI_API_KEY: 'xai-rotated-secret-value',
        base_url: 'https://api.x.ai/v1',
      },
    });
    expect(document.body.textContent).not.toContain('xai-rotated-secret-value');

    // Google Gemini mode switch (`engine-google-mode-pick`).
    expect(screen.getByTestId('engine-google-mode-status')).toHaveTextContent('google_vertex');
    await user.selectOptions(screen.getByTestId('engine-google-mode-pick'), 'google_ai_studio');
    expect(screen.getByTestId('engine-google-mode-status')).toHaveTextContent('google_ai_studio');

    // xAI Grok catalog filter + capability pills + cloud: prefix + pricing.
    await user.click(screen.getByTestId('models-filter-xai'));
    const rows = screen.getAllByTestId('model-row');
    expect(rows).toHaveLength(1);
    const grokRow = rows[0]!;
    expect(grokRow).toHaveTextContent('Grok 4');
    expect(grokRow).toHaveTextContent('cloud:xai/grok-4');
    expect(grokRow).toHaveTextContent('xAI');
    expect(grokRow).toHaveTextContent('Vision');
    expect(grokRow).toHaveTextContent('Tools');
    expect(grokRow).toHaveTextContent('Reasoning');
    expect(grokRow).toHaveTextContent('Structured Output');
    expect(grokRow).toHaveTextContent('256k ctx');
    expect(grokRow).toHaveTextContent('$3.00');
    expect(grokRow).toHaveTextContent('$15.00');
  });

  it('AC2: creates API key via apikey-create (shows secret once) and revokes key via apikey-revoke (marks Revoked)', async () => {
    const user = userEvent.setup();
    let keys: ApiKey[] = [];

    renderModels({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();

        if (url.pathname === '/api/v1/inference/models') {
          return jsonResponse({ items: SAMPLE_MODELS });
        }
        if (url.pathname === '/api/v1/billing/balance') {
          return jsonResponse({ balance_usd: 10, currency: 'USD' });
        }
        if (url.pathname === '/api/v1/credentials') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/api-keys' && method === 'GET') {
          return jsonResponse({ items: keys });
        }
        if (url.pathname === '/api/v1/api-keys' && method === 'POST') {
          const body = (await input.json()) as { name?: string; scopes?: string[] };
          const created: ApiKey = {
            id: 'key_new_1',
            name: body.name || 'CI key',
            scopes: body.scopes ?? ['inference:use'],
            created_at: '2026-12-12T12:00:00Z',
          };
          keys = [created, ...keys];
          return jsonResponse({ ...created, key: 'hugo_sk_once_only_token' });
        }
        if (url.pathname === '/api/v1/api-keys/key_new_1' && method === 'DELETE') {
          keys = keys.map((k) =>
            k.id === 'key_new_1' ? { ...k, revoked_at: '2026-12-12T12:10:00Z' } : k,
          );
          return jsonResponse(null, 204);
        }
        return jsonResponse({}, 404);
      },
    });

    await screen.findByTestId('models-apikeys-panel');
    await user.type(screen.getByTestId('apikey-name-input'), 'CI Pipeline Key');
    await user.click(screen.getByTestId('apikey-create'));

    // Key shown once.
    const secretBanner = await screen.findByTestId('apikey-secret-once');
    expect(secretBanner).toHaveTextContent('hugo_sk_once_only_token');
    expect(secretBanner).toHaveTextContent('Shown once');

    // Revoke marks key as Revoked.
    const keyRow = () =>
      screen
        .getAllByTestId('apikey-row')
        .find((el) => el.getAttribute('data-key-id') === 'key_new_1')!;
    await user.click(within(keyRow()).getByTestId('apikey-revoke'));
    await waitFor(() => {
      expect(within(keyRow()).getByTestId('apikey-status-pill')).toHaveTextContent('Revoked');
    });
    expect(within(keyRow()).queryByTestId('apikey-revoke')).not.toBeInTheDocument();
  });

  it('AC3: handles 403 error with retry, empty catalog state, and offline state cleanly', async () => {
    const user = userEvent.setup();
    let calls = 0;

    renderModels({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/billing/balance') {
          return jsonResponse({ balance_usd: 0, currency: 'USD' });
        }
        if (url.pathname === '/api/v1/api-keys' || url.pathname === '/api/v1/credentials') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/inference/models') {
          calls += 1;
          if (calls === 1) {
            return jsonResponse(
              { title: 'Forbidden', status: 403, code: 'forbidden', detail: 'Inference forbidden' },
              403,
            );
          }
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    const retryBtn = await screen.findByTestId('models-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);

    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC4: renders ready governance view with zero 403 fetches for real viewer@acme.test policy, requires credential:write+credential:admin for BYOK edits, and forbids callers lacking all S17 permissions', async () => {
    const viewerRequests: string[] = [];
    const { unmount } = renderModels({
      email: 'viewer@acme.test',
      permissions: VIEWER_PERMISSIONS,
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        viewerRequests.push(url.pathname);
        return jsonResponse({}, 403);
      },
    });

    expect(await screen.findByTestId('screen-models')).toBeInTheDocument();
    expect(await screen.findByTestId('models-viewer-notice')).toBeInTheDocument();
    expect(screen.getByTestId('models-profiles-tab')).toHaveAttribute('href', '/models/profiles');
    expect(screen.queryByTestId('shell-forbidden')).not.toBeInTheDocument();
    expect(screen.queryByTestId('engine-add-key')).not.toBeInTheDocument();
    expect(screen.queryByTestId('engine-google-mode-pick')).not.toBeInTheDocument();
    expect(screen.queryByTestId('apikey-create')).not.toBeInTheDocument();
    expect(screen.queryByTestId('models-apikeys-panel')).not.toBeInTheDocument();
    expect(viewerRequests).toEqual([]);
    unmount();

    // Finding 9: caller with credential:read + credential:write + api_key:admin (lacking credential:admin) sees read-only engine status but no write controls.
    const { unmount: unmountMember } = renderModels({
      email: 'member@acme.test',
      permissions: [
        'inference:use',
        'credential:read',
        'credential:write',
        'api_key:admin',
        'self:read',
      ],
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/inference/models') {
          return jsonResponse({ items: SAMPLE_MODELS });
        }
        if (url.pathname === '/api/v1/credentials' || url.pathname === '/api/v1/api-keys') {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByTestId('models-engines-card')).toBeInTheDocument();
    expect(screen.queryByTestId('engine-add-key')).not.toBeInTheDocument();
    expect(screen.queryByTestId('engine-google-mode-pick')).not.toBeInTheDocument();
    expect(screen.queryByTestId('engine-connect-xai')).not.toBeInTheDocument();
    unmountMember();

    renderModels({
      email: 'viewer@acme.test',
      permissions: ['self:read'],
      fetch: async () => jsonResponse({}, 404),
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
  });

  it('surfaces HTTP 403 on GET /api/v1/api-keys with explicit error and retry state instead of empty list', async () => {
    const user = userEvent.setup();
    let apiKeyAttempts = 0;

    renderModels({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/inference/models') {
          return jsonResponse({ items: SAMPLE_MODELS });
        }
        if (url.pathname === '/api/v1/billing/balance') {
          return jsonResponse({ balance_usd: 15, currency: 'USD' });
        }
        if (url.pathname === '/api/v1/credentials') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/api-keys') {
          apiKeyAttempts += 1;
          if (apiKeyAttempts === 1) {
            return jsonResponse(
              { title: 'Forbidden', status: 403, code: 'forbidden', detail: 'API keys denied' },
              403,
            );
          }
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByTestId('apikeys-error')).toHaveTextContent('API keys denied');
    await user.click(screen.getByTestId('apikeys-retry'));
    await waitFor(() => {
      expect(screen.queryByTestId('apikeys-error')).not.toBeInTheDocument();
    });
    expect(screen.getByText('No tenant API keys created yet.')).toBeInTheDocument();
  });

  it('paginates engine credentials, gates mutations on credential load/error, refreshes version on 409 rotate conflict, and reconciles external revoke/recreate', async () => {
    const user = userEvent.setup();
    let credentialsErrorOnce = true;
    let rotateConflictOnce = true;
    let phase: 'initial' | 'rotated_stale' | 'externally_revoked' | 'externally_recreated' =
      'initial';
    const capturedRotateVersions: number[] = [];
    const capturedRotatePaths: string[] = [];

    const page1Cred: Credential = {
      id: 'cred_other_1',
      scope: 'account',
      name: 'billing:webhook',
      kind: 'api_token',
      site_patterns: [],
      key_version: 'v1',
      allowed_tools: [],
      allowed_bot_ids: [],
      created_by: 'usr_1',
      version: 1,
      created_at: '2026-12-12T10:00:00Z',
    };
    const makeOpenAiCred = (id: string, version: number): Credential => ({
      id,
      scope: 'account',
      name: 'engine:openai',
      kind: 'api_token',
      site_patterns: [],
      key_version: 'v1',
      allowed_tools: [],
      allowed_bot_ids: [],
      created_by: 'usr_1',
      version,
      created_at: '2026-12-12T10:00:00Z',
    });

    renderModels({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();

        if (url.pathname === '/api/v1/inference/models') {
          return jsonResponse({ items: SAMPLE_MODELS });
        }
        if (url.pathname === '/api/v1/billing/balance') {
          return jsonResponse({ balance_usd: 15, currency: 'USD' });
        }
        if (url.pathname === '/api/v1/api-keys') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/credentials' && method === 'GET') {
          if (credentialsErrorOnce) {
            credentialsErrorOnce = false;
            return jsonResponse(
              { title: 'Unavailable', status: 503, code: 'unavailable', detail: 'Vault down' },
              503,
            );
          }
          const cursor = url.searchParams.get('cursor');
          if (!cursor) {
            return jsonResponse({ items: [page1Cred], next_cursor: 'page_2' });
          }
          if (phase === 'initial') {
            return jsonResponse({ items: [makeOpenAiCred('cred_oai_1', 1)] });
          }
          if (phase === 'rotated_stale') {
            return jsonResponse({ items: [makeOpenAiCred('cred_oai_1', 2)] });
          }
          if (phase === 'externally_revoked') {
            return jsonResponse({ items: [] });
          }
          return jsonResponse({ items: [makeOpenAiCred('cred_oai_recreated', 1)] });
        }
        if (url.pathname.startsWith('/api/v1/credentials/') && url.pathname.endsWith('/rotate')) {
          const body = (await input.json()) as { expected_version: number };
          capturedRotatePaths.push(url.pathname);
          capturedRotateVersions.push(body.expected_version);
          if (rotateConflictOnce) {
            rotateConflictOnce = false;
            phase = 'rotated_stale';
            return jsonResponse(
              {
                title: 'Conflict',
                status: 409,
                code: 'conflict',
                detail: 'credential conflict or stale version',
              },
              409,
            );
          }
          const rotated = makeOpenAiCred('cred_oai_1', body.expected_version + 1);
          phase = 'externally_revoked';
          return jsonResponse(rotated, 200);
        }
        return jsonResponse({}, 404);
      },
    });

    // When GET /api/v1/credentials fails, error + retry render and BYOK controls stay disabled.
    expect(await screen.findByTestId('engines-credentials-error')).toHaveTextContent('Vault down');
    expect(screen.getByTestId('engine-add-key')).toBeDisabled();
    expect(screen.getByTestId('engine-connect-openai')).toBeDisabled();

    // Retry paginates across page 1 + page 2 and discovers engine:openai on page 2.
    await user.click(screen.getByTestId('engines-credentials-retry'));
    await waitFor(() => {
      expect(screen.getByTestId('engine-status-openai')).toHaveTextContent('Connected');
    });
    expect(screen.getByTestId('engine-add-key')).toBeEnabled();

    // First rotate hits 409 stale version -> invalidates credentials query and refreshes to version 2.
    await user.click(screen.getByTestId('engine-connect-openai'));
    await user.type(await screen.findByTestId('engine-key-input'), 'sk-openai-new-1');
    await user.click(screen.getByTestId('engine-save-key'));
    expect(await screen.findByTestId('engine-form-error')).toHaveTextContent(
      'credential conflict or stale version',
    );
    expect(capturedRotateVersions).toEqual([1]);

    // Retry immediately uses refreshed expected_version: 2; post-mutation refetch sees external revocation and never resurrects it.
    await user.click(screen.getByTestId('engine-save-key'));
    await waitFor(() => {
      expect(capturedRotateVersions).toEqual([1, 2]);
      expect(screen.getByTestId('engine-status-openai')).toHaveTextContent('Not connected');
    });
    expect(capturedRotatePaths).toEqual([
      '/api/v1/credentials/cred_oai_1/rotate',
      '/api/v1/credentials/cred_oai_1/rotate',
    ]);
  });

  it('AC6: renders loading state while catalog loads and displays explicit text status labels on every model row', async () => {
    let resolveModels!: (resp: Response) => void;
    const pending = new Promise<Response>((resolve) => {
      resolveModels = resolve;
    });

    renderModels({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/inference/models') {
          return pending;
        }
        if (url.pathname === '/api/v1/billing/balance') {
          return jsonResponse({ balance_usd: 15, currency: 'USD' });
        }
        if (url.pathname === '/api/v1/api-keys' || url.pathname === '/api/v1/credentials') {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    await waitFor(() => {
      expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    });
    resolveModels(jsonResponse({ items: SAMPLE_MODELS }));
    const rows = await screen.findAllByTestId('model-row');
    expect(rows.length).toBe(3);
    for (const row of rows) {
      expect(row).toHaveTextContent('Enabled');
      expect(row).toHaveTextContent('Cloud');
    }
  });

  it('CR-023: renders accessible (i) info popovers on known BYOK provider keys and connect dialog', async () => {
    const user = userEvent.setup();
    renderModels({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/inference/models') {
          return jsonResponse({ items: SAMPLE_MODELS });
        }
        if (url.pathname === '/api/v1/billing/balance') {
          return jsonResponse({ balance_usd: 15, currency: 'USD' });
        }
        if (url.pathname === '/api/v1/api-keys' || url.pathname === '/api/v1/credentials') {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    const xaiTrigger = await screen.findByTestId('secret-info-trigger-XAI_API_KEY');
    expect(xaiTrigger).toHaveAttribute('aria-label', 'About XAI_API_KEY');
    expect(xaiTrigger).toHaveAttribute('aria-expanded', 'false');

    await user.click(xaiTrigger);
    expect(xaiTrigger).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('secret-info-popover-XAI_API_KEY')).toHaveTextContent(
      'https://api.x.ai/v1',
    );

    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('secret-info-popover-XAI_API_KEY')).not.toBeInTheDocument();
    expect(xaiTrigger).toHaveAttribute('aria-expanded', 'false');

    // Open connect dialog and verify dialog (i) trigger works for selected provider
    // and pressing Escape closes ONLY the popover without dismissing the parent modal
    // or propagating Escape to ancestor dialog listeners.
    await user.click(screen.getByTestId('engine-connect-xai'));
    const dialogEl = await screen.findByTestId('engine-add-key-dialog');
    const ancestorEscapes: string[] = [];
    const onDialogKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        ancestorEscapes.push('escape-bubbled');
      }
    };
    dialogEl.addEventListener('keydown', onDialogKeyDown);

    const dialogTrigger = await screen.findByTestId('engine-dialog-secret-info-trigger-XAI_API_KEY');
    await user.click(dialogTrigger);
    expect(screen.getByTestId('engine-dialog-secret-info-popover-XAI_API_KEY')).toHaveTextContent(
      'console.x.ai',
    );

    await user.keyboard('{Escape}');
    expect(
      screen.queryByTestId('engine-dialog-secret-info-popover-XAI_API_KEY'),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('engine-add-key-dialog')).toBeInTheDocument();
    expect(dialogTrigger).toHaveFocus();
    expect(ancestorEscapes).toEqual([]);

    dialogEl.removeEventListener('keydown', onDialogKeyDown);
  });
});
