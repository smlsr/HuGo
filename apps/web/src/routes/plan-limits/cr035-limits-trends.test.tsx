import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet, type PermissionCheck } from '../../app/auth';
import { PlanLimitsRoute } from './route';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeEntitlements(perMemberEnabled = true, teamEnabled = true) {
  return {
    account_id: '01J00000000000000000ACME00',
    plan_id: 'team',
    plan_name: 'Team',
    price_monthly_cents: 14900,
    currency: 'usd',
    limits: {
      max_bots: 50,
      max_companions: 20,
      max_always_on: 5,
      computer_hours_per_mo: 500,
      max_routines_per_bot: 50,
      inference_credit_usd: 150,
      storage_gb: 250,
      allowed_sizes: ['small', 'standard', 'large'],
      allowed_providers: ['docker', 'e2b'],
    },
    plan_defaults: {
      max_bots: 50,
      max_companions: 20,
      max_always_on: 5,
      computer_hours_per_mo: 500,
      max_routines_per_bot: 50,
      inference_credit_usd: 150,
      storage_gb: 250,
      allowed_sizes: ['small', 'standard', 'large'],
      allowed_providers: ['docker', 'e2b'],
    },
    usage: {
      bots: 6,
      companions: 3,
      managed_companions: 2,
      own_provider_companions: 1,
      local_docker_computers: 0,
      always_on: 1,
      computer_hours_used: 42,
      routines_max_per_bot: 4,
      inference_credit_used_usd: 22.5,
      storage_gb_used: 12,
    },
    overrides: [],
    member_allocations: [],
    per_member_limits: {
      enabled: perMemberEnabled,
      monthly_tokens_limit: 2_000_000,
      max_bots_per_member: 10,
      max_companions_per_member: 3,
      monthly_runs_limit: 500,
      monthly_spend_cents_limit: 5000,
    },
    aggregate_team_limits: {
      enabled: teamEnabled,
      monthly_tokens_limit: 20_000_000,
      max_seats: 25,
      max_bots: 50,
      max_companions: 20,
      max_concurrent_runs: 15,
      monthly_spend_cents_limit: 50000,
    },
  };
}

function makeTrends(days: number) {
  return {
    account_id: '01J00000000000000000ACME00',
    period: '2026-12',
    window_days: days,
    current_tokens: 1_250_000,
    previous_tokens: 1_000_000,
    tokens_trend_pct: 25,
    current_cost_cents: 4200,
    previous_cost_cents: 5000,
    cost_trend_pct: -16,
    current_runs: 140,
    previous_runs: 140,
    runs_trend_pct: 0,
    daily: Array.from({ length: days }, (_, idx) => ({
      date: `2026-12-${String(idx + 1).padStart(2, '0')}`,
      tokens: (idx + 1) * 25_000,
      cost_cents: (idx + 1) * 120,
      runs: idx + 3,
      active_members: 2,
    })),
    members: [
      {
        user_id: '01J00000000000000000ACME01',
        display_name: 'Alice Owner',
        email: 'owner@acme.test',
        role: 'owner',
        tokens: 800_000,
        cost_cents: 2600,
        runs: 90,
        bots: 4,
        companions: 2,
        token_utilization_pct: 40,
        spend_utilization_pct: 52,
      },
    ],
  };
}

function renderPlan(perms: PermissionCheck[], fetchImpl: (req: Request) => Promise<Response>) {
  const bundle = createHugoApiClient({ fetch: fetchImpl, allowCookieRefresh: false });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: bundle.tokenStore,
    initialState: {
      status: 'authenticated',
      permissionsLoaded: true,
      permissions: toPermissionSet(perms),
      user: {
        id: '01J00000000000000000ACME01',
        email: 'owner@acme.test',
        name: 'Alice Owner',
        accountId: '01J00000000000000000ACME00',
      },
    },
  });

  return render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })}
    >
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>
          <PlanLimitsRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
});

describe('CR-035 AC4 S24 Per-Member / Aggregate Team Limits & Usage Trends Graphs', () => {
  it('renders monthly price, configurable member & team limits, inline edit save, and 7d/14d/30d SVG usage charts', async () => {
    const user = userEvent.setup();
    let currentEnt = makeEntitlements(true, true);
    const requestedTrendDays: number[] = [];
    let putPayload: Record<string, unknown> | null = null;

    renderPlan(
      [
        { obj: 'entitlement', act: 'read' },
        { obj: 'billing', act: 'admin' },
      ],
      async (req) => {
        const url = new URL(req.url, 'http://localhost');
        if (url.pathname === '/api/v1/entitlements' && req.method === 'GET') {
          return jsonResponse(currentEnt);
        }
        if (url.pathname === '/api/v1/entitlements/usage-trends' && req.method === 'GET') {
          const days = Number(url.searchParams.get('days') || '14');
          requestedTrendDays.push(days);
          return jsonResponse(makeTrends(days));
        }
        if (url.pathname === '/api/v1/entitlements/limits' && req.method === 'PUT') {
          putPayload = (await req.json()) as Record<string, unknown>;
          currentEnt = makeEntitlements(false, true);
          return jsonResponse(currentEnt);
        }
        return jsonResponse({}, 404);
      },
    );

    await waitFor(() => {
      expect(screen.getByTestId('plan-monthly-price-pill')).toHaveTextContent('$149/mo');
      expect(screen.getByTestId('plan-usage-trends-chart')).toBeInTheDocument();
    });

    expect(screen.getByTestId('plan-per-member-limits-card')).toHaveTextContent('Enabled');
    expect(screen.getByTestId('plan-aggregate-team-limits-card')).toHaveTextContent('Enabled');
    expect(screen.getByTestId('plan-trends-deltas')).toHaveTextContent('+25%');
    expect(screen.getByTestId('plan-trends-deltas')).toHaveTextContent('-16%');
    expect(screen.getByTestId('plan-member-utilization-list')).toHaveTextContent('Alice Owner');

    await user.click(screen.getByTestId('plan-trends-range-30'));
    await waitFor(() => {
      expect(requestedTrendDays).toContain(30);
    });

    await user.click(screen.getByTestId('plan-limits-edit-toggle'));
    expect(screen.getByTestId('plan-limits-editor-card')).toBeInTheDocument();

    await user.click(screen.getByTestId('plan-per-member-enabled-toggle'));
    await user.click(screen.getByTestId('plan-limits-save'));

    await waitFor(() => {
      expect(putPayload).not.toBeNull();
      expect(screen.getByTestId('plan-per-member-limits-card')).toHaveTextContent('Disabled');
    });
  });
});
