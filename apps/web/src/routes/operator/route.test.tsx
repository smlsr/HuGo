import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiClientProvider, createHugoApiClient, createMemoryTokenStore } from '../../app/api';
import { AuthProvider, createAuthController, type AuthUser } from '../../app/auth';
import { OperatorRoute } from './route';

const OPERATOR_USER: AuthUser = {
  id: '01J00000000000000000PLAT01',
  email: 'operator@hugo.test',
  name: 'Hugo Platform Operator',
  accountId: '01J0000000000000000000PLAT',
};

const STUB_FLEET = {
  status: 'ok',
  service: 'hugo-cloud-api',
  mode: 'live',
  checkedAt: '2026-12-12T10:00:00Z',
  version: '0.1.0.184.9d6463c87',
  allUp: true,
  allVersionMatch: true,
  totalServices: 2,
  upServices: 2,
  matchedServices: 2,
  services: [
    {
      service: 'hugo-cloud-api',
      program: 'Platform',
      module: 'API',
      kind: 'gateway',
      status: 'ok',
      version: '0.1.0.184.9d6463c87',
      versionMatch: true,
    },
  ],
  runnerd: [
    {
      service: 'runnerd-01',
      program: 'Runner',
      module: 'Box',
      kind: 'runnerd',
      status: 'ok',
      version: '0.1.0.184.9d6463c87',
      versionMatch: true,
    },
  ],
};

function renderOperatorRoute(options: {
  fetch: typeof globalThis.fetch;
  permissions: readonly string[];
}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const bundle = createHugoApiClient({ fetch: options.fetch });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: OPERATOR_USER,
      permissions: new Set(options.permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>
          <OperatorRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

function createDefaultOperatorFetch(overrides?: {
  onPutPlan?: (req: Request, body: Record<string, unknown>) => Response;
  onPutOverrides?: (req: Request, body: Record<string, unknown>) => Response;
  onPutPrice?: (req: Request, body: Record<string, unknown>) => Response;
  onPutVersionPolicy?: (req: Request, body: Record<string, unknown>) => Response;
  onPutDirectory?: (req: Request, body: Record<string, unknown>) => Response;
}) {
  const plans = [
    { id: 'free', name: 'Free', entitlements: { max_bots: 1, max_companions: 1 } },
    { id: 'pro', name: 'Pro', entitlements: { max_bots: 10, max_companions: 3 } },
  ];

  return vi.fn(async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/admin/fleet' && input.method === 'GET') {
      return new Response(JSON.stringify(STUB_FLEET), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/admin/plans' && input.method === 'GET') {
      return new Response(JSON.stringify({ items: plans }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname.startsWith('/api/v1/admin/plans/') && input.method === 'PUT') {
      const body = (await input.json()) as Record<string, unknown>;
      if (overrides?.onPutPlan) {
        return overrides.onPutPlan(input, body);
      }
      const planId = url.pathname.split('/').pop() ?? 'pro';
      const updated = {
        id: planId,
        name: String(body.name ?? 'Pro'),
        entitlements: (body.entitlements as Record<string, unknown>) ?? {},
      };
      return new Response(JSON.stringify(updated), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (
      url.pathname.endsWith('/entitlement-overrides') &&
      input.method === 'PUT'
    ) {
      const body = (await input.json()) as Record<string, unknown>;
      if (overrides?.onPutOverrides) {
        return overrides.onPutOverrides(input, body);
      }
      return new Response(
        JSON.stringify({
          account_id: '01J0000000000000000000ACME',
          plan_id: 'pro',
          plan_name: 'Pro',
          limits: {
            max_bots: 10,
            max_companions: 25,
            max_always_on: 1,
            allowed_sizes: ['small', 'standard'],
            allowed_providers: ['docker', 'e2b'],
            computer_hours_per_mo: 100,
            max_routines_per_bot: 50,
            inference_credit_usd: 50,
          },
          plan_defaults: {
            max_bots: 10,
            max_companions: 3,
            max_always_on: 1,
            allowed_sizes: ['small', 'standard'],
            allowed_providers: ['docker', 'e2b'],
            computer_hours_per_mo: 100,
            max_routines_per_bot: 50,
            inference_credit_usd: 50,
          },
          usage: {
            bots: 1,
            companions: 1,
            managed_companions: 1,
            own_provider_companions: 0,
            local_docker_computers: 0,
            always_on: 0,
            computer_hours_used: 1,
            routines_max_per_bot: 1,
            inference_credit_used_usd: 1,
          },
          overrides: [
            {
              key: 'max_companions',
              value: 25,
              set_by: 'operator@hugo.test',
              reason: String(body.reason ?? ''),
              set_at: '2026-12-12T10:05:00Z',
            },
          ],
          member_allocations: [],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/inference/models' && input.method === 'GET') {
      return new Response(
        JSON.stringify({
          items: [
            {
              id: 'gpt-5',
              display_name: 'GPT-5',
              provider: 'openai',
              upstream_model: 'openai/gpt-5',
              sku_kind: 'llm',
              rate_card_version: 'v1',
              input_per_mtok_micros: 2500000,
              output_per_mtok_micros: 10000000,
              embedding_per_mtok_micros: 130000,
              enabled: true,
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/operator/price-list' && input.method === 'PUT') {
      const body = (await input.json()) as Record<string, unknown>;
      if (overrides?.onPutPrice) {
        return overrides.onPutPrice(input, body);
      }
      return new Response(
        JSON.stringify({
          model: String(body.model ?? 'gpt-5'),
          sku_kind: String(body.sku_kind ?? 'llm'),
          provider: String(body.provider ?? 'openai'),
          upstream_model: String(body.upstream_model ?? 'openai/gpt-5'),
          unit_kind: String(body.unit_kind ?? 'token'),
          unit_price_micros: Number(body.unit_price_micros ?? 0),
          input_per_mtok_micros: Number(body.input_per_mtok_micros ?? 0),
          output_per_mtok_micros: Number(body.output_per_mtok_micros ?? 0),
          cache_read_per_mtok_micros: Number(body.cache_read_per_mtok_micros ?? 0),
          cache_write_per_mtok_micros: Number(body.cache_write_per_mtok_micros ?? 0),
          reasoning_per_mtok_micros: Number(body.reasoning_per_mtok_micros ?? 0),
          embedding_per_mtok_micros: Number(body.embedding_per_mtok_micros ?? 0),
          audio_in_per_min_micros: 0,
          audio_out_per_min_micros: 0,
          image_per_unit_micros: 0,
          markup_bps: Number(body.markup_bps ?? 1500),
          rate_card_version: String(body.rate_card_version ?? '2026-12-v2'),
          effective_from: String(body.effective_from ?? '2026-12-12T12:00:00Z'),
          enabled: true,
          previous_rate_card_version: 'v1',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/client/version-policy' && input.method === 'GET') {
      const plat = url.searchParams.get('platform') ?? 'web';
      return new Response(
        JSON.stringify({
          platform: plat,
          min_supported_version: '0.1.0',
          recommended_version: '0.1.0',
          force_update: false,
          update_url: `https://hugo.localtest.me/update/${plat}`,
          updated_at: '2026-12-12T00:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (
      url.pathname.startsWith('/api/v1/admin/client-version-policies/') &&
      input.method === 'PUT'
    ) {
      const body = (await input.json()) as Record<string, unknown>;
      if (overrides?.onPutVersionPolicy) {
        return overrides.onPutVersionPolicy(input, body);
      }
      const plat = url.pathname.split('/').pop() ?? 'web';
      return new Response(
        JSON.stringify({
          platform: plat,
          min_supported_version: String(body.min_supported_version ?? '0.2.0'),
          recommended_version: String(body.recommended_version ?? '0.2.1'),
          force_update: Boolean(body.force_update),
          update_url: String(body.update_url ?? 'https://hugo.localtest.me/update/web'),
          updated_at: '2026-12-12T12:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/integrations/directory' && input.method === 'GET') {
      return new Response(
        JSON.stringify({
          items: [
            {
              id: 'github-mcp',
              domain: 'github.com',
              vendor_name: 'GitHub',
              connector_kind: 'mcp',
              endpoint_url: 'https://api.githubcopilot.com/mcp/',
              auth_methods: ['api_key'],
              trust_tier: 'verified_vendor',
              capabilities: ['issues'],
            },
          ],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (
      url.pathname.startsWith('/api/v1/admin/integrations/directory/') &&
      input.method === 'PUT'
    ) {
      const body = (await input.json()) as Record<string, unknown>;
      if (overrides?.onPutDirectory) {
        return overrides.onPutDirectory(input, body);
      }
      const entryId = url.pathname.split('/').pop() ?? 'github-mcp';
      return new Response(
        JSON.stringify({
          id: entryId,
          domain_pattern: String(body.domain_pattern ?? 'github.com'),
          vendor_name: String(body.vendor_name ?? 'GitHub'),
          connector_kind: String(body.connector_kind ?? 'mcp'),
          endpoint_url: String(body.endpoint_url ?? 'https://api.githubcopilot.com/mcp/'),
          transport: String(body.transport ?? 'streamable_http'),
          auth_method: String(body.auth_method ?? 'oauth21'),
          trust_tier: String(body.trust_tier ?? 'verified_vendor'),
          capabilities: (body.capabilities as string[]) ?? [],
          signature: String(body.signature ?? ''),
          updated_at: '2026-12-12T12:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    return new Response('{}', { status: 404 });
  });
}

describe('WEB-OPERATOR (S29 /operator + CR-012 + CR-009)', () => {
  it('AC1: displays fleet health detail and saves a subscription plan via plan-save with Idempotency-Key', async () => {
    const user = userEvent.setup();
    let planIdemKey = '';
    const stubFetch = createDefaultOperatorFetch({
      onPutPlan: (req, body) => {
        planIdemKey = req.headers.get('Idempotency-Key') ?? '';
        return new Response(
          JSON.stringify({ id: 'pro', name: String(body.name), entitlements: body.entitlements }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      },
    });

    renderOperatorRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read', 'platform:admin'],
    });

    expect(await screen.findByTestId('operator-fleet-card')).toHaveTextContent('hugo-cloud-api');
    expect(screen.getByTestId('operator-fleet-card')).toHaveTextContent('runnerd-01');

    const nameInput = screen.getByTestId('operator-plan-name');
    await user.clear(nameInput);
    await user.type(nameInput, 'Pro Plus');
    await user.click(screen.getByTestId('plan-save'));

    expect(await screen.findByTestId('operator-status-banner')).toHaveTextContent(
      'Saved plan "Pro Plus" (pro).',
    );
    expect(planIdemKey).toMatch(/^plan-put-/);
  });

  it('AC2: applies an audited account entitlement override via override-save and lists it with reason', async () => {
    const user = userEvent.setup();
    let overrideKey = '';
    const stubFetch = createDefaultOperatorFetch({
      onPutOverrides: (req, body) => {
        overrideKey = req.headers.get('Idempotency-Key') ?? '';
        return new Response(
          JSON.stringify({
            account_id: '01J0000000000000000000ACME',
            plan_id: 'pro',
            plan_name: 'Pro',
            limits: {
              max_bots: 10,
              max_companions: 25,
              max_always_on: 1,
              allowed_sizes: ['small'],
              allowed_providers: ['docker'],
              computer_hours_per_mo: 100,
              max_routines_per_bot: 50,
              inference_credit_usd: 50,
            },
            plan_defaults: {
              max_bots: 10,
              max_companions: 3,
              max_always_on: 1,
              allowed_sizes: ['small'],
              allowed_providers: ['docker'],
              computer_hours_per_mo: 100,
              max_routines_per_bot: 50,
              inference_credit_usd: 50,
            },
            usage: {
              bots: 1,
              companions: 1,
              managed_companions: 1,
              own_provider_companions: 0,
              local_docker_computers: 0,
              always_on: 0,
              computer_hours_used: 0,
              routines_max_per_bot: 0,
              inference_credit_used_usd: 0,
            },
            overrides: [
              {
                key: 'max_companions',
                value: 25,
                set_by: 'operator@hugo.test',
                reason: String(body.reason),
                set_at: '2026-12-12T10:15:00Z',
              },
            ],
            member_allocations: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      },
    });

    renderOperatorRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read', 'platform:admin'],
    });

    await screen.findByTestId('operator-overrides-card');
    await user.clear(screen.getByTestId('operator-override-value'));
    await user.type(screen.getByTestId('operator-override-value'), '25');
    await user.type(screen.getByTestId('operator-override-reason'), 'Q4 enterprise surge');
    await user.click(screen.getByTestId('override-save'));

    const overridesList = await screen.findByTestId('operator-overrides-list');
    expect(overridesList).toHaveTextContent('max_companions = 25');
    expect(overridesList).toHaveTextContent('Q4 enterprise surge');
    expect(overrideKey).toMatch(/^entitlement-override-/);
  });

  it('AC-CR012-1: publishes a versioned SKU price_list rate card via sku-price-save, hydrates embedding_per_mtok_micros, and clears omitted catalog fields so stale defaults cannot overwrite stored rates', async () => {
    const user = userEvent.setup();
    let skuKey = '';
    let lastPriceBody: Record<string, unknown> | null = null;
    const stubFetch = createDefaultOperatorFetch({
      onPutPrice: (req, body) => {
        skuKey = req.headers.get('Idempotency-Key') ?? '';
        lastPriceBody = body;
        return new Response(
          JSON.stringify({
            model: String(body.model),
            sku_kind: String(body.sku_kind),
            provider: String(body.provider),
            upstream_model: String(body.upstream_model),
            unit_kind: String(body.unit_kind),
            unit_price_micros: Number(body.unit_price_micros),
            input_per_mtok_micros: Number(body.input_per_mtok_micros),
            output_per_mtok_micros: Number(body.output_per_mtok_micros),
            cache_read_per_mtok_micros: Number(body.cache_read_per_mtok_micros),
            cache_write_per_mtok_micros: Number(body.cache_write_per_mtok_micros),
            reasoning_per_mtok_micros: Number(body.reasoning_per_mtok_micros),
            embedding_per_mtok_micros: Number(body.embedding_per_mtok_micros),
            audio_in_per_min_micros: Number(body.audio_in_per_min_micros),
            audio_out_per_min_micros: Number(body.audio_out_per_min_micros),
            image_per_unit_micros: Number(body.image_per_unit_micros),
            markup_bps: Number(body.markup_bps),
            rate_card_version: String(body.rate_card_version),
            effective_from: '2026-12-15T00:00:00Z',
            enabled: true,
            previous_rate_card_version: 'v1',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      },
    });

    renderOperatorRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read', 'platform:admin', 'inference:use'],
    });

    expect(await screen.findByTestId('operator-price-list-table')).toHaveTextContent('gpt-5');

    // Loading SKU hydrates embedding_per_mtok_micros and clears fields omitted by GET /inference/models.
    await user.click(screen.getByRole('button', { name: 'Load' }));
    expect(screen.getByTestId('sku-embedding-micros')).toHaveValue(130000);
    expect(screen.getByTestId('sku-catalog-omissions-notice')).toBeInTheDocument();
    expect(screen.getByTestId('sku-unit-kind-select')).toHaveValue('');
    expect(screen.getByTestId('sku-markup-bps')).toHaveValue(null);
    expect(screen.getByTestId('sku-unit-micros')).toHaveValue(null);
    expect(screen.getByTestId('sku-audio-in-micros')).toHaveValue(null);
    expect(screen.getByTestId('sku-audio-out-micros')).toHaveValue(null);
    expect(screen.getByTestId('sku-image-micros')).toHaveValue(null);

    // Explicitly re-enter omitted fields before publishing full-replacement PUT.
    await user.selectOptions(screen.getByTestId('sku-unit-kind-select'), 'token');
    await user.type(screen.getByTestId('sku-unit-micros'), '0');
    await user.type(screen.getByTestId('sku-audio-in-micros'), '500');
    await user.type(screen.getByTestId('sku-audio-out-micros'), '1000');
    await user.type(screen.getByTestId('sku-image-micros'), '2500');
    await user.type(screen.getByTestId('sku-markup-bps'), '1200');
    await user.type(screen.getByTestId('sku-rate-version'), '2026-12-v2');
    await user.click(screen.getByTestId('sku-price-save'));

    const priceResult = await screen.findByTestId('sku-price-result');
    expect(priceResult).toHaveTextContent('Active 2026-12-v2');
    expect(priceResult).toHaveTextContent('archived v1');
    expect(lastPriceBody).toMatchObject({
      embedding_per_mtok_micros: 130000,
      audio_in_per_min_micros: 500,
      audio_out_per_min_micros: 1000,
      image_per_unit_micros: 2500,
      markup_bps: 1200,
    });
    expect(skuKey).toMatch(/^sku-price-put-/);
  });

  it('AC-CR009-1: toggles force-update, saves client version policy via operator-min-version-save, hydrates auth_methods while clearing redacted/omitted directory fields on Edit, and saves known directory entry', async () => {
    const user = userEvent.setup();
    let versionKey = '';
    let dirKey = '';
    let sentForceUpdate = false;
    let lastDirBody: Record<string, unknown> | null = null;

    const stubFetch = createDefaultOperatorFetch({
      onPutVersionPolicy: (req, body) => {
        versionKey = req.headers.get('Idempotency-Key') ?? '';
        sentForceUpdate = Boolean(body.force_update);
        return new Response(
          JSON.stringify({
            platform: 'web',
            min_supported_version: String(body.min_supported_version),
            recommended_version: String(body.recommended_version),
            force_update: sentForceUpdate,
            update_url: String(body.update_url),
            updated_at: '2026-12-12T12:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      },
      onPutDirectory: (req, body) => {
        dirKey = req.headers.get('Idempotency-Key') ?? '';
        lastDirBody = body;
        return new Response(
          JSON.stringify({
            id: 'github-mcp',
            domain_pattern: String(body.domain_pattern),
            vendor_name: String(body.vendor_name),
            connector_kind: String(body.connector_kind),
            endpoint_url: String(body.endpoint_url),
            transport: String(body.transport),
            auth_method: String(body.auth_method),
            trust_tier: String(body.trust_tier),
            capabilities: (body.capabilities as string[]) ?? [],
            signature: String(body.signature),
            updated_at: '2026-12-12T12:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      },
    });

    renderOperatorRoute({
      fetch: stubFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read', 'platform:admin', 'integration_policy:read'],
    });

    await screen.findByTestId('operator-version-policy-card');

    // Toggle force-update ON and raise min version to 0.2.0.
    await user.click(screen.getByTestId('operator-force-update-toggle'));
    const minInput = screen.getByTestId('operator-min-version-input');
    const recInput = screen.getByTestId('operator-recommended-version-input');
    await user.clear(minInput);
    await user.type(minInput, '0.2.0');
    await user.clear(recInput);
    await user.type(recInput, '0.2.1');
    await user.click(screen.getByTestId('operator-min-version-save'));

    const verStatus = await screen.findByTestId('operator-version-policy-status');
    expect(verStatus).toHaveTextContent('Forced');
    expect(verStatus).toHaveTextContent('min 0.2.0');
    expect(sentForceUpdate).toBe(true);
    expect(versionKey).toMatch(/^version-policy-put-/);

    // Edit directory entry hydrates auth_methods ('api_key') and clears redacted/omitted fields.
    const dirRow = await screen.findByTestId('operator-directory-row');
    await user.click(dirRow.querySelector('button')!);
    expect(screen.getByTestId('operator-directory-auth')).toHaveValue('api_key');
    expect(screen.getByTestId('operator-directory-redacted-notice')).toHaveTextContent(
      'https://api.githubcopilot.com/mcp/',
    );
    expect(screen.getByTestId('operator-directory-endpoint')).toHaveValue('');
    expect(screen.getByTestId('operator-directory-transport')).toHaveValue('');
    expect(screen.getByTestId('operator-directory-signature')).toHaveValue('');

    // Re-enter full unredacted endpoint, transport, and fresh signature before saving.
    await user.type(
      screen.getByTestId('operator-directory-endpoint'),
      'https://api.githubcopilot.com/mcp/?org=acme',
    );
    await user.selectOptions(screen.getByTestId('operator-directory-transport'), 'sse');
    await user.type(screen.getByTestId('operator-directory-signature'), 'ed25519:fresh-sig');
    await user.click(screen.getByTestId('operator-directory-save'));

    const dirStatus = await screen.findByTestId('operator-directory-status');
    expect(dirStatus).toHaveTextContent('github-mcp');
    expect(dirStatus).toHaveTextContent('github.com');
    expect(lastDirBody).toMatchObject({
      auth_method: 'api_key',
      endpoint_url: 'https://api.githubcopilot.com/mcp/?org=acme',
      transport: 'sse',
      signature: 'ed25519:fresh-sig',
    });
    expect(dirKey).toMatch(/^directory-entry-put-/);
  });

  it('AC-AUTHZ-SECONDARY: skips unauthorized inference/directory queries for pure role:operator and surfaces errors when permitted queries fail', async () => {
    const requestedPaths: string[] = [];
    const operatorOnlyFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      requestedPaths.push(url.pathname);
      if (url.pathname === '/api/v1/admin/fleet') {
        return new Response(JSON.stringify(STUB_FLEET), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/admin/plans') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/client/version-policy') {
        return new Response(
          JSON.stringify({
            platform: 'web',
            min_supported_version: '0.1.0',
            recommended_version: '0.1.0',
            force_update: false,
            update_url: 'https://hugo.localtest.me/update/web',
            updated_at: '2026-12-12T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'Forbidden', status: 403 }), {
        status: 403,
        headers: { 'Content-Type': 'application/problem+json' },
      });
    });

    const firstRender = renderOperatorRoute({
      fetch: operatorOnlyFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read', 'platform:admin'],
    });

    expect(await screen.findByTestId('operator-fleet-card')).toBeInTheDocument();
    expect(screen.getByTestId('operator-price-list-unavailable')).toBeInTheDocument();
    expect(screen.getByTestId('operator-directory-unavailable')).toBeInTheDocument();
    expect(requestedPaths).not.toContain('/api/v1/inference/models');
    expect(requestedPaths).not.toContain('/api/v1/integrations/directory');
    expect(screen.queryByText('0 active SKUs')).not.toBeInTheDocument();
    expect(screen.queryByText('0 entries')).not.toBeInTheDocument();
    firstRender.unmount();

    // When secondary read permissions ARE granted and endpoints fail, explicit errors render instead of 0-count pills.
    renderOperatorRoute({
      fetch: operatorOnlyFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read', 'platform:admin', 'inference:use', 'integration_policy:read'],
    });

    expect(await screen.findByTestId('operator-price-list-error')).toHaveTextContent('Forbidden');
    expect(await screen.findByTestId('operator-directory-error')).toHaveTextContent('Forbidden');
    expect(screen.queryByText('0 active SKUs')).not.toBeInTheDocument();
    expect(screen.queryByText('0 entries')).not.toBeInTheDocument();
  });

  it('AC3: renders loading, 403 error+retry, empty, and offline states and AC4/AC6: gates operator console via getMyPermissions', async () => {
    const user = userEvent.setup();

    // Non-operator persona lacks platform:read -> shell-forbidden (AC4).
    const { unmount } = renderOperatorRoute({
      fetch: vi.fn() as unknown as typeof globalThis.fetch,
      permissions: ['member:read'],
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('plan-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('sku-price-save')).not.toBeInTheDocument();
    unmount();

    // Empty state when fleet has no services and no plans.
    const emptyFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/admin/fleet') {
        return new Response(
          JSON.stringify({
            ...STUB_FLEET,
            totalServices: 0,
            upServices: 0,
            matchedServices: 0,
            services: [],
            runnerd: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });
    const emptyRender = renderOperatorRoute({
      fetch: emptyFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read'],
    });
    expect(await screen.findByText('No fleet or plan records available')).toBeInTheDocument();
    emptyRender.unmount();

    // Loading -> 403 error -> retry -> ready (read-only platform:read hides admin actions) -> offline.
    let resolveFirst!: (res: Response) => void;
    let attempts = 0;
    const flakyFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/admin/fleet') {
        attempts += 1;
        if (attempts === 1) {
          return new Promise<Response>((resolve) => {
            resolveFirst = resolve;
          });
        }
        return new Response(JSON.stringify(STUB_FLEET), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/admin/plans') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    renderOperatorRoute({
      fetch: flakyFetch as unknown as typeof globalThis.fetch,
      permissions: ['platform:read'],
    });

    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    await waitFor(() => {
      expect(resolveFirst).toBeTypeOf('function');
    });
    act(() => {
      resolveFirst(
        new Response(JSON.stringify({ detail: 'Forbidden by Casbin', status: 403 }), {
          status: 403,
          headers: { 'Content-Type': 'application/problem+json' },
        }),
      );
    });

    const retry = await screen.findByTestId('operator-retry');
    await user.click(retry);
    expect(await screen.findByTestId('operator-fleet-card')).toBeInTheDocument();
    expect(screen.queryByTestId('plan-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('override-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('sku-price-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('operator-min-version-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('operator-directory-save')).not.toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });
});
