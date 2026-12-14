import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  AuthProvider,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  toPermissionSet,
  type PermissionCheck,
} from '../../app';
import { PersonalByokModelsPanel } from '../byok/PersonalByokModelsPanel';
import { HealthRoute } from '../health/route';
import { TeamInferenceRoute } from '../team-inference/route';
import { PlatformBifrostPage } from './PlatformBifrostPage';
import { PlatformModelsKeysPage } from './PlatformModelsKeysPage';
import { PlatformOrgsPage } from './PlatformOrgsPage';
import { PlatformPlansPage } from './PlatformPlansPage';
import { PlatformUsersPage } from './PlatformUsersPage';

const PLATFORM_PERMS: readonly PermissionCheck[] = [
  { obj: 'platform_bifrost', act: 'read' },
  { obj: 'platform_bifrost', act: 'write' },
  { obj: 'platform_bifrost', act: 'admin' },
  { obj: 'platform_plan', act: 'read' },
  { obj: 'platform_plan', act: 'write' },
  { obj: 'platform_org', act: 'read' },
  { obj: 'platform_org', act: 'write' },
  { obj: 'platform_org', act: 'admin' },
  { obj: 'platform_user', act: 'read' },
  { obj: 'platform_user', act: 'write' },
  { obj: 'team_inference', act: 'read' },
  { obj: 'team_inference', act: 'admin' },
  { obj: 'user_byok', act: 'read' },
  { obj: 'user_byok', act: 'write' },
  { obj: 'self', act: 'read' },
];

function renderWithAuth(
  customFetch: typeof fetch,
  children: React.ReactNode,
  sharedQueryClient?: QueryClient,
) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-token' });
  const { client } = createHugoApiClient({
    baseUrl: 'http://localhost',
    tokenStore,
    fetch: customFetch,
  });
  const auth = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: '01J00000000000000000USER01',
        email: 'admin@acme.test',
        name: 'Acme Admin',
        accountId: '01J0000000000000000000ACME',
      },
      permissions: toPermissionSet(PLATFORM_PERMS),
      permissionsLoaded: true,
    },
  });
  const queryClient =
    sharedQueryClient ??
    new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={auth}>{children}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CR-034 End-to-End Platform Governance, Plans, Bifrost Router, Org Policies & System Health', () => {
  it('AC2: PlatformPlansPage renders non-wrapping quota cards and saves per-plan cloud_inference_models subset', async () => {
    const user = userEvent.setup();
    let savedPatch: Record<string, unknown> | null = null;
    const plans = [
      {
        id: 'plan-pro',
        slug: 'pro',
        display_name: 'Pro',
        description: 'Pro tier',
        kind: 'org',
        tier: 'pro',
        price_cents: 4900,
        currency: 'USD',
        billing_interval: 'month',
        status: 'active',
        is_default: false,
        is_public: true,
        account_count: 3,
        quotas: {
          max_bots: 10,
          max_seats: 10,
          max_companions: 2,
          max_always_on: 1,
          computer_hours_per_mo: 50,
          max_routines_per_bot: 25,
          monthly_token_limit: 5_000_000,
          monthly_spend_limit_usd: 50,
          inference_credit_usd: 50,
          storage_gb: 50,
          allowed_sizes: ['small', 'standard'],
          allowed_providers: ['docker', 'e2b'],
          hugo_inference_enabled: true,
          cloud_inference_models: ['hugo/fast', 'hugo/pro'],
        },
        created_at: '2026-01-01T00:00:00Z',
        updated_at: '2026-01-01T00:00:00Z',
      },
    ];

    const stubFetch: typeof fetch = async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/platform/plans' && req.method === 'GET') {
        return new Response(JSON.stringify({ items: plans, total: plans.length }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/platform/bifrost/models' && req.method === 'GET') {
        return new Response(
          JSON.stringify({
            revision: 'rev-1',
            enabled_models: ['hugo/fast', 'hugo/pro'],
            items: [
              {
                model_id: 'hugo/fast',
                display_name: 'HuGo Fast',
                provider: 'google',
                provider_display_name: 'Google Gemini',
                enabled_in_router: true,
                catalog_enabled: true,
              },
              {
                model_id: 'hugo/pro',
                display_name: 'HuGo Pro',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                enabled_in_router: true,
                catalog_enabled: true,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/plans/plan-pro' && req.method === 'PATCH') {
        savedPatch = (await req.json()) as Record<string, unknown>;
        const nextQuotas = (savedPatch.quotas ?? plans[0]!.quotas) as (typeof plans)[0]['quotas'];
        plans[0] = { ...plans[0]!, quotas: nextQuotas };
        return new Response(JSON.stringify(plans[0]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    };

    renderWithAuth(stubFetch, <PlatformPlansPage />);

    expect(await screen.findByTestId('platform-plan-cloud-models-plan-pro')).toHaveTextContent(
      'HuGo Fast',
    );
    await user.click(screen.getByTestId('platform-plan-edit-plan-pro'));
    expect(await screen.findByTestId('platform-plan-models-picker')).toBeInTheDocument();

    // Uncheck hugo/pro so only hugo/fast remains assigned to this Plan.
    await user.click(screen.getByTestId('platform-plan-model-toggle-hugo/pro'));
    await user.click(screen.getByTestId('platform-plan-form-submit'));

    await waitFor(() => {
      const quotas = savedPatch?.quotas as { cloud_inference_models?: string[] } | undefined;
      expect(quotas?.cloud_inference_models).toEqual(['hugo/fast']);
    });
  });

  it('AC3: PlatformBifrostPage toggles enabled Cloud Bifrost models and PlatformModelsKeysPage displays catalog status', async () => {
    const user = userEvent.setup();
    let enabledModels = ['hugo/fast', 'hugo/pro'];
    let lastPutEnabled: string[] | null = null;

    const stubFetch: typeof fetch = async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/platform/bifrost/status') {
        return new Response(
          JSON.stringify({ service: 'hugo-bifrost', health: 'ok', google_backend_mode: 'google_vertex' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/bifrost/config') {
        return new Response(
          JSON.stringify({ revision: 'bf-1', config_text: 'providers: {}', google_backend_mode: 'google_vertex' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/bifrost/providers') {
        return new Response(
          JSON.stringify({
            items: [
              {
                provider_id: 'openai',
                provider: 'openai',
                credential_source: 'platform_managed',
                health: 'ok',
                fingerprint: 'sha256:abc1',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/bifrost/models' && req.method === 'GET') {
        return new Response(
          JSON.stringify({
            revision: 'bf-1',
            enabled_models: enabledModels,
            items: [
              {
                model_id: 'hugo/fast',
                display_name: 'HuGo Fast',
                provider: 'google',
                provider_display_name: 'Google Gemini',
                upstream_model: 'gemini-2.5-flash',
                context_window: 1_000_000,
                supports_tools: true,
                supports_vision: true,
                enabled_in_router: enabledModels.includes('hugo/fast'),
                catalog_enabled: true,
              },
              {
                model_id: 'hugo/pro',
                display_name: 'HuGo Pro',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                upstream_model: 'gpt-4.1',
                context_window: 128_000,
                supports_tools: true,
                supports_vision: true,
                enabled_in_router: enabledModels.includes('hugo/pro'),
                catalog_enabled: true,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/platform/bifrost/models' && req.method === 'PUT') {
        const body = (await req.json()) as { enabled_models: string[] };
        enabledModels = body.enabled_models;
        lastPutEnabled = body.enabled_models;
        return new Response(
          JSON.stringify({
            revision: 'bf-2',
            enabled_models: enabledModels,
            items: [
              {
                model_id: 'hugo/fast',
                display_name: 'HuGo Fast',
                provider: 'google',
                provider_display_name: 'Google Gemini',
                upstream_model: 'gemini-2.5-flash',
                enabled_in_router: enabledModels.includes('hugo/fast'),
                catalog_enabled: true,
              },
              {
                model_id: 'hugo/pro',
                display_name: 'HuGo Pro',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                upstream_model: 'gpt-4.1',
                enabled_in_router: enabledModels.includes('hugo/pro'),
                catalog_enabled: true,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };

    const bfView = renderWithAuth(stubFetch, <PlatformBifrostPage />);
    expect(await screen.findByTestId('bifrost-model-toggle-hugo/pro')).toBeChecked();
    await user.click(screen.getByTestId('bifrost-model-toggle-hugo/pro'));
    await user.click(screen.getByTestId('bifrost-models-save'));
    await waitFor(() => {
      expect(lastPutEnabled).toEqual(['hugo/fast']);
      expect(screen.getByTestId('bifrost-action-banner')).toHaveTextContent('1 of 2 enabled');
    });
    bfView.unmount();

    renderWithAuth(stubFetch, <PlatformModelsKeysPage />);
    expect(await screen.findByTestId('models-catalog-row-hugo/fast')).toHaveTextContent(
      'Enabled in Bifrost',
    );
    expect(screen.getByTestId('models-catalog-row-hugo/pro')).toHaveTextContent(
      'Disabled in Bifrost',
    );
  });

  it('AC4: TeamInferenceRoute toggles cloud_inference_enabled & allow_personal_byok and PersonalByokModelsPanel enforces policy UX', async () => {
    const user = userEvent.setup();
    let savedTeamPut: Record<string, unknown> | null = null;

    const teamFetch: typeof fetch = async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/team/inference' && req.method === 'GET') {
        return new Response(
          JSON.stringify({
            account_id: '01J0000000000000000000ACME',
            account_name: 'Acme Robotics',
            account_kind: 'org',
            cloud_inference_enabled: true,
            allow_personal_byok: true,
            plan_cloud_inference_enabled: true,
            plan_cloud_inference_models: ['hugo/fast'],
            team_token_enabled: true,
            team_token_available: true,
            team_byok_enabled: true,
            monthly_budget_micros: 100_000_000,
            current_spend_micros: 0,
            remaining_budget_micros: 100_000_000,
            enabled_models: ['cloud:hugo/fast'],
            available_catalog_models: [],
            byok_keys: [],
            version: 1,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/team/inference' && req.method === 'PUT') {
        savedTeamPut = (await req.json()) as Record<string, unknown>;
        return new Response(
          JSON.stringify({
            account_id: '01J0000000000000000000ACME',
            account_name: 'Acme Robotics',
            account_kind: 'org',
            cloud_inference_enabled: savedTeamPut.cloud_inference_enabled,
            allow_personal_byok: savedTeamPut.allow_personal_byok,
            plan_cloud_inference_enabled: true,
            team_token_enabled: true,
            team_token_available: true,
            team_byok_enabled: true,
            monthly_budget_micros: 100_000_000,
            current_spend_micros: 0,
            remaining_budget_micros: 100_000_000,
            enabled_models: ['cloud:hugo/fast'],
            available_catalog_models: [],
            byok_keys: [],
            version: 2,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };

    const teamView = renderWithAuth(teamFetch, <TeamInferenceRoute />);
    expect(await screen.findByTestId('team-personal-tokens-pill')).toHaveTextContent(
      'Personal Tokens Allowed',
    );
    await user.click(screen.getByTestId('team-cloud-inference-toggle'));
    await user.click(screen.getByTestId('team-personal-tokens-toggle'));
    await user.click(screen.getByTestId('team-inference-save'));
    await waitFor(() => {
      expect(savedTeamPut?.cloud_inference_enabled).toBe(false);
      expect(savedTeamPut?.allow_personal_byok).toBe(false);
      expect(screen.getByTestId('team-personal-tokens-pill')).toHaveTextContent(
        'Personal Tokens Disabled',
      );
    });
    teamView.unmount();

    // PersonalByokModelsPanel shows policy disabled banner and disables add/rotate/toggle when Org disables personal tokens.
    const byokFetch: typeof fetch = async (input) => {
      const url = new URL(
        typeof input === 'string' ? input : input instanceof Request ? input.url : String(input),
        'http://localhost',
      );
      if (url.pathname === '/api/v1/me/byok/keys') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'key-1',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                label: 'My Key',
                fingerprint: 'sha256:1234',
                status: 'active',
                created_at: '2026-01-01T00:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/me/byok/models') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'mod-1',
                key_id: 'key-1',
                key_label: 'My Key',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                model_id: 'gpt-4.1',
                model_ref: 'personal_byok:mod-1',
                display_name: 'My GPT-4.1',
                enabled: true,
                context_window: 128000,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/me/available-models') {
        return new Response(
          JSON.stringify({
            user_id: '01J00000000000000000USER01',
            user_display_name: 'Acme Member',
            account_id: '01J0000000000000000000ACME',
            account_name: 'Acme Robotics',
            account_kind: 'org',
            cloud_inference_enabled: false,
            personal_tokens_allowed: false,
            personal_tokens_policy_note:
              'Personal BYOK tokens are disabled by Organization policy for Acme Robotics.',
            team_token_available: false,
            team_byok_available: true,
            bifrost_boundary_note: 'Only HuGo Inference routes through Cloud Bifrost.',
            hugo_inference: [],
            team_org: [],
            personal_byok: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };

    renderWithAuth(byokFetch, <PersonalByokModelsPanel />);
    expect(await screen.findByTestId('personal-byok-disabled-banner')).toHaveTextContent(
      'Personal BYOK tokens are disabled by Organization policy',
    );
    expect(screen.getByTestId('my-byok-key-add')).toBeDisabled();
    expect(screen.getByTestId('my-byok-key-rotate-key-1')).toBeDisabled();
    expect(screen.getByTestId('my-byok-model-add')).toBeDisabled();
    expect(screen.getByTestId('my-byok-model-toggle-mod-1')).toBeDisabled();
    // Cleanup actions (revoke & delete) remain enabled!
    expect(screen.getByTestId('my-byok-key-revoke-key-1')).not.toBeDisabled();
    expect(screen.getByTestId('my-byok-model-delete-mod-1')).not.toBeDisabled();
  });

  it('AC5: HealthRoute renders Computer Image, Plugins & Schema as UP when both corpus rows are up and version-matched, and DEGRADED when plugins drifts', async () => {
    const buildInfo = {
      version: '0.1.0.42.abcdef0',
      baseVersion: '0.1.0',
      build: '42',
      shortHash: 'abcdef0',
      commit: 'abcdef0',
      buildDate: '2026-12-14T00:00:00Z',
    };
    const healthyFetch: typeof fetch = async () =>
      new Response(
        JSON.stringify({
          status: 'ok',
          allUp: true,
          allVersionMatch: true,
          schemaVersion: '0031',
          gateway: {
            service: 'hugo-cloud-api',
            version: '0.1.0.42.abcdef0',
            commit: 'abcdef0',
            buildDate: '2026-12-14T00:00:00Z',
            status: 'ok',
          },
          services: [
            {
              service: 'hugo-cloud-api',
              kind: 'service',
              version: '0.1.0.42.abcdef0',
              commit: 'abcdef0',
              buildDate: '2026-12-14T00:00:00Z',
              status: 'ok',
              versionMatch: true,
            },
            {
              service: 'computer-image',
              kind: 'corpus',
              version: '0.1.0.42.abcdef0',
              commit: 'abcdef0',
              buildDate: '2026-12-14T00:00:00Z',
              status: 'ok',
              versionMatch: true,
            },
            {
              service: 'plugins-bundle',
              kind: 'corpus',
              version: '0.1.0.42.abcdef0',
              commit: 'abcdef0',
              buildDate: '2026-12-14T00:00:00Z',
              status: 'ok',
              versionMatch: true,
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );

    const healthyView = renderWithAuth(healthyFetch, <HealthRoute buildInfo={buildInfo} />);
    const corpusCard = await screen.findByTestId('health-card-corpus');
    expect(corpusCard).toHaveTextContent('UP');
    expect(corpusCard).not.toHaveTextContent('DEGRADED');
    expect(corpusCard).toHaveTextContent('0.1.0.42.abcdef0');
    expect(corpusCard).toHaveTextContent('v0031');
    healthyView.unmount();

    // When plugins-bundle has versionMatch: false, card must show DEGRADED.
    const driftedFetch: typeof fetch = async () =>
      new Response(
        JSON.stringify({
          status: 'degraded',
          allUp: true,
          allVersionMatch: false,
          schemaVersion: '0031',
          gateway: {
            service: 'hugo-cloud-api',
            version: '0.1.0.42.abcdef0',
            commit: 'abcdef0',
            buildDate: '2026-12-14T00:00:00Z',
            status: 'ok',
          },
          services: [
            {
              service: 'computer-image',
              kind: 'corpus',
              version: '0.1.0.42.abcdef0',
              commit: 'abcdef0',
              buildDate: '2026-12-14T00:00:00Z',
              status: 'ok',
              versionMatch: true,
            },
            {
              service: 'plugins-bundle',
              kind: 'corpus',
              version: '0.1.0.41.9999999',
              commit: '9999999',
              buildDate: '2026-12-13T00:00:00Z',
              status: 'ok',
              versionMatch: false,
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );

    renderWithAuth(driftedFetch, <HealthRoute buildInfo={buildInfo} />);
    expect(await screen.findByTestId('health-card-corpus')).toHaveTextContent('DEGRADED');
  });

  it('shares the bifrost models QueryClient cache cleanly between S43 and S58 without shape crash', async () => {
    const sharedQueryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: 60_000 } },
    });
    const fetchMock: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/platform/bifrost/models')) {
        return new Response(
          JSON.stringify({
            revision: 'rev-1',
            enabled_models: ['hugo/fast'],
            items: [
              {
                model_id: 'hugo/fast',
                display_name: 'HuGo Fast',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                enabled_in_router: true,
                catalog_enabled: true,
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/platform/bifrost/providers')) {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/api/v1/platform/bifrost/config')) {
        return new Response(
          JSON.stringify({ revision: 'rev-1', config_text: 'providers: {}', google_backend_mode: 'google_vertex' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/platform/bifrost/overview')) {
        return new Response(
          JSON.stringify({
            service_name: 'HuGo Inference Service',
            routing_plane: 'cloud_bifrost',
            boundary_policy: 'Cloud Bifrost only',
            router_health: 'ok',
            google_backend_mode: 'google_vertex',
            active_provider_pools: ['openai'],
            upstream_providers: [],
            offered_models: [],
            enabled_models: ['hugo/fast'],
            metering: {
              period_days: 30,
              total_requests: 0,
              total_input_tokens: 0,
              total_output_tokens: 0,
              total_cost_micros: 0,
              active_org_accounts: 1,
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(
        JSON.stringify({ service: 'hugo-bifrost', health: 'ok', google_backend_mode: 'google_vertex' }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    };

    // Navigate S43 -> S58 -> S43 reusing the exact same QueryClient cache.
    const s43First = renderWithAuth(fetchMock, <PlatformBifrostPage />, sharedQueryClient);
    expect(await screen.findByTestId('bifrost-model-toggle-hugo/fast')).toBeChecked();
    s43First.unmount();

    const s58 = renderWithAuth(fetchMock, <PlatformModelsKeysPage />, sharedQueryClient);
    expect(await screen.findByTestId('models-catalog-row-hugo/fast')).toBeVisible();
    s58.unmount();

    const s43Second = renderWithAuth(fetchMock, <PlatformBifrostPage />, sharedQueryClient);
    expect(await screen.findByTestId('bifrost-model-toggle-hugo/fast')).toBeChecked();
    s43Second.unmount();
  });

  it('S57 regression: assigning an Individual user to an Org defaults role to member instead of owner', async () => {
    const user = userEvent.setup();
    const captured: { body: Record<string, unknown> | null } = { body: null };
    const fetchMock: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (input instanceof Request ? input.method : init?.method ?? 'GET').toUpperCase();
      if (url.includes('/api/v1/platform/orgs')) {
        return new Response(
          JSON.stringify({
            items: [
              { id: 'org-acme', slug: 'acme', name: 'Acme Corp', kind: 'org', plan_id: 'pro', max_seats: 25, member_count: 1, bot_count: 1, policy_rule_count: 0, created_at: '2026-01-01T00:00:00Z' },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/membership') && method === 'PUT') {
        const raw = input instanceof Request ? await input.clone().text() : String(init?.body ?? '{}');
        captured.body = JSON.parse(raw || '{}') as Record<string, unknown>;
        return new Response(
          JSON.stringify({
            id: 'usr-solo',
            email: 'solo@example.test',
            display_name: 'Solo User',
            status: 'active',
            membership_type: 'member',
            primary_account_id: 'org-acme',
            primary_account_name: 'Acme Corp',
            primary_account_kind: 'org',
            primary_role: String(captured.body.role ?? 'member'),
            memberships: [],
            created_at: '2026-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(
        JSON.stringify({
          items: [
            {
              id: 'usr-solo',
              email: 'solo@example.test',
              display_name: 'Solo User',
              status: 'active',
              membership_type: 'individual',
              primary_account_id: 'acct-personal',
              primary_account_name: 'Solo Personal',
              primary_account_kind: 'personal',
              primary_role: 'owner',
              memberships: [],
              created_at: '2026-01-01T00:00:00Z',
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    };

    renderWithAuth(fetchMock, <PlatformUsersPage />);
    const roleSelect = (await screen.findByTestId('platform-user-role-select-usr-solo')) as HTMLSelectElement;
    expect(roleSelect.value).toBe('member');

    await user.click(screen.getByTestId('platform-user-assign-save-usr-solo'));
    await waitFor(() => {
      expect(captured.body).not.toBeNull();
    });
    expect(captured.body?.role).toBe('member');
  });

  it('S56 regression: Edit Plan shows stale Bifrost-disabled models so admins can uncheck them', async () => {
    const user = userEvent.setup();
    const captured: { body: Record<string, unknown> | null } = { body: null };
    const fetchMock: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (input instanceof Request ? input.method : init?.method ?? 'GET').toUpperCase();
      if (url.includes('/api/v1/platform/bifrost/models')) {
        return new Response(
          JSON.stringify({
            items: [
              {
                model_id: 'hugo/fast',
                display_name: 'HuGo Fast',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                enabled_in_router: true,
                catalog_enabled: true,
              },
              {
                model_id: 'hugo/legacy',
                display_name: 'HuGo Legacy',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                enabled_in_router: false,
                catalog_enabled: true,
              },
            ],
            enabled_models: ['hugo/fast'],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/platform/plans') && method === 'PATCH') {
        const raw = input instanceof Request ? await input.clone().text() : String(init?.body ?? '{}');
        captured.body = JSON.parse(raw || '{}') as Record<string, unknown>;
        return new Response(JSON.stringify({ id: 'plan-1', slug: 'pro', display_name: 'Pro', kind: 'org', tier: 'pro', price_cents: 2900, currency: 'USD', billing_interval: 'month', status: 'active', is_default: false, is_public: true, quotas: { max_bots: 5, max_seats: 10, max_companions: 2, max_always_on: 1, computer_hours_per_mo: 20, max_routines_per_bot: 10, monthly_token_limit: 1000000, monthly_spend_limit_usd: 10, inference_credit_usd: 10, storage_gb: 10, allowed_sizes: ['small'], allowed_providers: ['docker'], hugo_inference_enabled: true, cloud_inference_models: ['hugo/fast'] } }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      return new Response(
        JSON.stringify({
          items: [
            {
              id: 'plan-1',
              slug: 'pro',
              display_name: 'Pro',
              kind: 'org',
              tier: 'pro',
              price_cents: 2900,
              currency: 'USD',
              billing_interval: 'month',
              status: 'active',
              is_default: false,
              is_public: true,
              quotas: {
                max_bots: 5,
                max_seats: 10,
                max_companions: 2,
                max_always_on: 1,
                computer_hours_per_mo: 20,
                max_routines_per_bot: 10,
                monthly_token_limit: 1000000,
                monthly_spend_limit_usd: 10,
                inference_credit_usd: 10,
                storage_gb: 10,
                allowed_sizes: ['small'],
                allowed_providers: ['docker'],
                hugo_inference_enabled: true,
                cloud_inference_models: ['hugo/fast', 'hugo/legacy'],
              },
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    };

    renderWithAuth(fetchMock, <PlatformPlansPage />);
    await user.click(await screen.findByTestId('platform-plan-edit-plan-1'));

    const legacyCheckbox = await screen.findByTestId('platform-plan-model-toggle-hugo/legacy');
    expect(legacyCheckbox).toBeChecked();
    expect(screen.getByTestId('platform-plan-models-picker')).toHaveTextContent('Disabled on Bifrost');

    await user.click(legacyCheckbox);
    await user.click(screen.getByTestId('platform-plan-form-submit'));
    await waitFor(() => {
      expect(captured.body).not.toBeNull();
    });
    const quotas = captured.body?.quotas as { cloud_inference_models?: string[] } | undefined;
    expect(quotas?.cloud_inference_models).toEqual(['hugo/fast']);
  });

  it('S52 regression: Create Org submits an active plan from planOptions when pro is absent', async () => {
    const user = userEvent.setup();
    const captured: { body: Record<string, unknown> | null } = { body: null };
    const fetchMock: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      const method = (input instanceof Request ? input.method : init?.method ?? 'GET').toUpperCase();
      if (url.includes('/api/v1/platform/plans')) {
        return new Response(
          JSON.stringify({
            items: [
              { id: 'enterprise', slug: 'enterprise', display_name: 'Enterprise', kind: 'org', tier: 'enterprise', price_cents: 9900, currency: 'USD', billing_interval: 'month', status: 'active', is_default: false, is_public: true, quotas: { max_bots: 50, max_seats: 100, max_companions: 10, max_always_on: 5, computer_hours_per_mo: 500, max_routines_per_bot: 100, monthly_token_limit: 50000000, monthly_spend_limit_usd: 500, inference_credit_usd: 500, storage_gb: 200, allowed_sizes: ['standard'], allowed_providers: ['docker'], hugo_inference_enabled: true } },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/platform/orgs') && method === 'POST') {
        const raw = input instanceof Request ? await input.clone().text() : String(init?.body ?? '{}');
        captured.body = JSON.parse(raw || '{}') as Record<string, unknown>;
        return new Response(
          JSON.stringify({ id: 'org-new', slug: 'beta', name: 'Beta Inc', kind: 'org', plan_id: 'enterprise', max_seats: 100, member_count: 1, bot_count: 0, policy_rule_count: 0, created_at: '2026-01-01T00:00:00Z' }),
          { status: 201, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    };

    renderWithAuth(fetchMock, <PlatformOrgsPage />);
    await user.click(await screen.findByTestId('platform-org-create-open'));
    const planSelect = (await screen.findByTestId('platform-org-create-plan')) as HTMLSelectElement;
    await waitFor(() => {
      expect(planSelect.value).toBe('enterprise');
    });
    await user.type(screen.getByTestId('platform-org-create-name'), 'Beta Inc');
    await user.type(screen.getByTestId('platform-org-create-slug'), 'beta-inc');
    await user.click(screen.getByTestId('platform-org-create-submit'));
    await waitFor(() => {
      expect(captured.body).not.toBeNull();
    });
    expect(captured.body?.plan_id).toBe('enterprise');
  });

  it('S55 regression: empty keys & models still displays Org Admin disabled banner and available models card', async () => {
    const fetchMock: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes('/api/v1/me/available-models')) {
        return new Response(
          JSON.stringify({
            account_id: 'org-acme',
            account_name: 'Acme Corp',
            account_kind: 'org',
            cloud_inference_enabled: false,
            personal_tokens_allowed: false,
            hugo_inference: [],
            team_org: [],
            personal_byok: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    renderWithAuth(fetchMock, <PersonalByokModelsPanel />);
    expect(await screen.findByTestId('personal-byok-disabled-banner')).toBeVisible();
    expect(screen.getByTestId('my-available-models-card')).toBeVisible();
  });
});
