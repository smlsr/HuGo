import { QueryClient, QueryClientProvider, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen } from '@testing-library/react';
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
import { PlanLimitsRoute, type CheckoutSession, type Entitlements } from './index';

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'entitlement', act: 'read' },
  { obj: 'account', act: 'read' },
  { obj: 'billing', act: 'admin' },
  { obj: 'self', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'entitlement', act: 'read' },
  { obj: 'self', act: 'read' },
];

const SAMPLE_ENTITLEMENTS: Entitlements = {
  account_id: 'acct_acme',
  plan_id: 'pro',
  plan_name: 'Pro',
  limits: {
    max_bots: 10,
    max_companions: 5,
    max_always_on: 2,
    allowed_sizes: ['small', 'standard', 'large'],
    allowed_providers: ['docker', 'e2b', 'fly'],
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
    computer_hours_per_mo: 50,
    max_routines_per_bot: 50,
    inference_credit_usd: 50,
  },
  usage: {
    bots: 4,
    companions: 4,
    managed_companions: 3,
    own_provider_companions: 1,
    local_docker_computers: 2,
    always_on: 1,
    computer_hours_used: 42.5,
    routines_max_per_bot: 12,
    inference_credit_used_usd: 18.25,
  },
  overrides: [
    {
      key: 'max_companions',
      value: 5,
      set_by: 'operator@hugo.test',
      reason: 'Enterprise pilot expansion',
      set_at: '2026-12-05T12:00:00Z',
    },
  ],
  member_allocations: [
    {
      user_id: '*',
      max_bots: 3,
      max_companions: 2,
      max_always_on: 1,
      computer_hours_per_mo: 25,
    },
  ],
};

function renderPlanLimits(opts: {
  permissions?: readonly PermissionCheck[];
  fetchImpl: typeof fetch;
  onCheckoutOpen?: (session: CheckoutSession) => void;
  forcedState?: 'loading' | 'empty' | 'error' | 'ready' | 'offline';
}) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-token' });
  const { client } = createHugoApiClient({
    baseUrl: 'http://localhost',
    tokenStore,
    fetch: opts.fetchImpl,
  });
  const auth = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        name: 'Acme Owner',
        accountId: 'acct_acme',
      },
      permissions: toPermissionSet(opts.permissions ?? OWNER_PERMS),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={auth}>
          <PlanLimitsRoute
            forcedState={opts.forcedState}
            onCheckoutOpen={opts.onCheckoutOpen}
          />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

function createHappyPlanFetch(hooks?: {
  onCheckout?: (body: Record<string, unknown>, req: Request) => void;
}) {
  return vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
    const req = input instanceof Request ? input : new Request(String(input));
    const url = new URL(req.url, 'http://localhost');

    if (url.pathname === '/api/v1/entitlements') {
      return new Response(JSON.stringify(SAMPLE_ENTITLEMENTS), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/accounts/acct_acme') {
      return new Response(
        JSON.stringify({
          id: 'acct_acme',
          name: 'Acme Robotics',
          slug: 'acme',
          plan_id: 'pro',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/billing/checkout' && req.method === 'POST') {
      const body = (await req.json()) as Record<string, unknown>;
      hooks?.onCheckout?.(body, req);
      return new Response(
        JSON.stringify({
          id: 'cs_upgrade_01',
          url: 'https://billing.fake.local/checkout/cs_upgrade_01',
          amount_micros: 49_000_000,
          currency: 'usd',
          status: 'open',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    return new Response('{}', { status: 404 });
  });
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
});

describe('WEB-PLAN-LIMITS (S24: Plan and limits)', () => {
  it('AC1: Given seeded owner@acme.test on /portal/plan, when plan-upgrade is activated, then checkout opens', async () => {
    const user = userEvent.setup();
    const checkouts: CheckoutSession[] = [];
    const requests: Array<{ body: Record<string, unknown>; key: string | null }> = [];

    renderPlanLimits({
      fetchImpl: createHappyPlanFetch({
        onCheckout: (body, req) => requests.push({ body, key: req.headers.get('Idempotency-Key') }),
      }),
      onCheckoutOpen: (s) => checkouts.push(s),
    });

    expect(await screen.findByTestId('plan-summary-card')).toHaveTextContent('Acme Robotics');
    expect(screen.getByTestId('quota-bots')).toHaveTextContent('4 / 10');
    expect(screen.getByTestId('quota-companions')).toHaveTextContent('Near limit');
    expect(screen.getByTestId('plan-overrides-table')).toHaveTextContent('Enterprise pilot expansion');
    expect(screen.getByTestId('plan-member-allocations-table')).toHaveTextContent(
      'All members (default)',
    );

    await user.click(screen.getByTestId('plan-upgrade'));

    expect(await screen.findByTestId('plan-checkout-banner')).toHaveTextContent('cs_upgrade_01');
    expect(checkouts).toHaveLength(1);
    expect(requests[0]?.key).toMatch(/^plan-upgrade-/);
    expect((requests[0]?.body.metadata as Record<string, unknown>)?.target_plan).toBe('team');
  });

  it('AC1b: Disables plan-upgrade on top plan (team) and flags zero-allowance limits (e.g. free max_always_on=0) as 100% At limit', async () => {
    const user = userEvent.setup();
    const checkouts: Record<string, unknown>[] = [];

    // 1. Top plan ('team') has no higher seeded tier -> button is disabled and never posts 'enterprise'.
    const teamFetch = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/entitlements') {
        return new Response(
          JSON.stringify({ ...SAMPLE_ENTITLEMENTS, plan_id: 'team', plan_name: 'Team' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/accounts/acct_acme') {
        return new Response(
          JSON.stringify({ id: 'acct_acme', name: 'Acme Robotics', slug: 'acme', plan_id: 'team' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/billing/checkout') {
        checkouts.push((await req.json()) as Record<string, unknown>);
        return new Response('{}', { status: 400 });
      }
      return new Response('{}', { status: 404 });
    });

    const { unmount } = renderPlanLimits({ fetchImpl: teamFetch });
    expect(await screen.findByTestId('plan-summary-card')).toHaveTextContent('Team');
    const teamBtn = screen.getByTestId('plan-upgrade');
    expect(teamBtn).toBeDisabled();
    expect(teamBtn).toHaveTextContent('Top plan active');
    expect(checkouts).toHaveLength(0);
    unmount();

    // 2. Free plan with max_always_on=0, always_on=0 -> meter shows 100% used & 'At limit', upgrade targets 'pro'.
    const freeFetch = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/entitlements') {
        return new Response(
          JSON.stringify({
            ...SAMPLE_ENTITLEMENTS,
            plan_id: 'free',
            plan_name: 'Free',
            limits: { ...SAMPLE_ENTITLEMENTS.limits, max_always_on: 0 },
            usage: { ...SAMPLE_ENTITLEMENTS.usage, always_on: 0 },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/accounts/acct_acme') {
        return new Response(
          JSON.stringify({ id: 'acct_acme', name: 'Acme Robotics', slug: 'acme', plan_id: 'free' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/billing/checkout' && req.method === 'POST') {
        checkouts.push((await req.json()) as Record<string, unknown>);
        return new Response(
          JSON.stringify({
            id: 'cs_free_to_pro',
            url: 'https://billing.fake.local/checkout/cs_free_to_pro',
            amount_micros: 29_000_000,
            currency: 'usd',
            status: 'open',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderPlanLimits({ fetchImpl: freeFetch });
    const alwaysOnMeter = await screen.findByTestId('quota-always-on');
    expect(alwaysOnMeter).toHaveTextContent('0 / 0');
    expect(alwaysOnMeter).toHaveTextContent('100% used');
    expect(alwaysOnMeter).toHaveTextContent('At limit');

    const upgradeBtn = screen.getByTestId('plan-upgrade');
    expect(upgradeBtn).toBeEnabled();
    await user.click(upgradeBtn);
    expect(await screen.findByTestId('plan-checkout-banner')).toHaveTextContent('cs_free_to_pro');
    expect((checkouts[0]?.metadata as Record<string, unknown>)?.target_plan).toBe('pro');
  });

  it('AC1c: Keeps plan-upgrade enabled when optional getAccount fails (HTTP 403) once entitlements.plan_id resolves', async () => {
    const user = userEvent.setup();
    const checkouts: Record<string, unknown>[] = [];
    const baseFetch = createHappyPlanFetch({
      onCheckout: (body) => checkouts.push(body),
    });
    const fetchAccount403 = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/accounts/acct_acme') {
        return new Response(
          JSON.stringify({ title: 'Forbidden', detail: 'account:read denied', status: 403 }),
          { status: 403, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return baseFetch(input);
    });

    renderPlanLimits({ fetchImpl: fetchAccount403 });

    expect(await screen.findByTestId('plan-summary-card')).toHaveTextContent('acct_acme');
    const upgradeBtn = screen.getByTestId('plan-upgrade');
    expect(upgradeBtn).toBeEnabled();
    await user.click(upgradeBtn);
    expect(await screen.findByTestId('plan-checkout-banner')).toHaveTextContent('cs_upgrade_01');
    expect((checkouts[0]?.metadata as Record<string, unknown>)?.target_plan).toBe('team');
  });

  it('AC2: Given API answers 403 or client is offline, renders error/offline state with retry and no unhandled exception', async () => {
    const user = userEvent.setup();
    let calls = 0;

    const happy = createHappyPlanFetch();
    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/entitlements') {
        calls += 1;
        if (calls === 1) {
          return new Response(
            JSON.stringify({ title: 'Forbidden', detail: 'Entitlements denied', status: 403 }),
            { status: 403, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
      }
      return happy(input);
    });

    renderPlanLimits({ fetchImpl });

    const retryBtn = await screen.findByTestId('plan-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.getByText(/Entitlements denied/)).toBeInTheDocument();

    await user.click(retryBtn);
    expect(await screen.findByTestId('plan-limits-grid')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });

    expect(await screen.findByTestId('plan-status-pill')).toHaveTextContent('Offline');
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    expect(screen.getByTestId('plan-retry')).toBeInTheDocument();
  });

  it('AC3: Given viewer@acme.test with entitlement:read but without billing:admin, plan-upgrade is hidden', async () => {
    renderPlanLimits({
      permissions: VIEWER_PERMS,
      fetchImpl: createHappyPlanFetch(),
    });

    expect(await screen.findByTestId('plan-limits-grid')).toBeInTheDocument();
    expect(screen.queryByTestId('plan-upgrade')).not.toBeInTheDocument();
  });

  it('AC4 & AC5: Renders loading, empty, and forbidden states cleanly with visible text status labels', async () => {
    const fetchImpl = createHappyPlanFetch();

    const { unmount: u1 } = renderPlanLimits({ fetchImpl, forcedState: 'loading' });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.getByTestId('plan-status-pill')).toHaveTextContent('Loading');
    u1();

    const { unmount: u2 } = renderPlanLimits({ fetchImpl, forcedState: 'empty' });
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    expect(screen.getByTestId('plan-status-pill')).toHaveTextContent('No plan assigned');
    u2();

    renderPlanLimits({ permissions: [{ obj: 'self', act: 'read' }], fetchImpl });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('plan-upgrade')).not.toBeInTheDocument();
  });
});
