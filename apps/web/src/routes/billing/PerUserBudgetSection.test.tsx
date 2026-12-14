import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet, type PermissionCheck } from '../../app/auth';
import { PerUserBudgetSection } from './PerUserBudgetSection';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeBudgetPayload(overrides?: { enabled?: boolean; soft?: number; hard?: number; version?: number }) {
  return {
    account_id: '01J00000000000000000ACME00',
    period: '2026-12',
    config: {
      enabled: overrides?.enabled ?? true,
      soft_budget_cents: overrides?.soft ?? 1500,
      hard_budget_cents: overrides?.hard ?? 5000,
      version: overrides?.version ?? 1,
    },
    members: [
      {
        user_id: '01J00000000000000000ACME01',
        display_name: 'Alice Owner',
        email: 'owner@acme.test',
        role: 'owner',
        spend_cents: 800,
        spend_micros: 8_000_000,
        status: 'ok' as const,
        soft_pct: 53,
        hard_pct: 16,
      },
      {
        user_id: '01J00000000000000000ACME02',
        display_name: 'Bob Member',
        email: 'bob@acme.test',
        role: 'member',
        spend_cents: 2200,
        spend_micros: 22_000_000,
        status: 'soft_alert_sent' as const,
        soft_pct: 147,
        hard_pct: 44,
      },
      {
        user_id: '01J00000000000000000ACME03',
        display_name: 'Carol Capped',
        email: 'carol@acme.test',
        role: 'member',
        spend_cents: 5100,
        spend_micros: 51_000_000,
        status: 'hard_stopped' as const,
        soft_pct: 340,
        hard_pct: 102,
      },
    ],
  };
}

function renderSection(perms: PermissionCheck[], fetchImpl: (req: Request) => Promise<Response>) {
  const bundle = createHugoApiClient({
    fetch: fetchImpl,
    allowCookieRefresh: false,
  });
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
          <PerUserBudgetSection enabled />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
});

describe('CR-035 AC3 S23 Per-User Budget Section', () => {
  it('renders member statuses (OK, Soft Alert Sent, Hard Stopped) and saves updated soft/hard thresholds', async () => {
    const user = userEvent.setup();
    let savedBody: Record<string, unknown> | null = null;
    let payload = makeBudgetPayload();

    renderSection(
      [
        { obj: 'billing', act: 'read' },
        { obj: 'billing', act: 'admin' },
      ],
      async (req) => {
        const url = new URL(req.url, 'http://localhost');
        if (url.pathname === '/api/v1/billing/per-user-budget' && req.method === 'GET') {
          return jsonResponse(payload);
        }
        if (url.pathname === '/api/v1/billing/per-user-budget' && req.method === 'PUT') {
          savedBody = (await req.json()) as Record<string, unknown>;
          payload = makeBudgetPayload({
            enabled: Boolean(savedBody.enabled),
            soft: Number(savedBody.soft_budget_cents),
            hard: Number(savedBody.hard_budget_cents),
            version: 2,
          });
          return jsonResponse(payload);
        }
        return jsonResponse({}, 404);
      },
    );

    await waitFor(() => {
      expect(screen.getByTestId('per-user-budget-members-table')).toBeInTheDocument();
    });
    expect(screen.getByTestId('per-user-budget-member-01J00000000000000000ACME01')).toHaveTextContent('OK');
    expect(screen.getByTestId('per-user-budget-member-01J00000000000000000ACME02')).toHaveTextContent('Soft Alert Sent');
    expect(screen.getByTestId('per-user-budget-member-01J00000000000000000ACME03')).toHaveTextContent('Hard Stopped');

    const softInput = screen.getByTestId('per-user-budget-soft-input');
    const hardInput = screen.getByTestId('per-user-budget-hard-input');
    await user.clear(softInput);
    await user.type(softInput, '20.00');
    await user.clear(hardInput);
    await user.type(hardInput, '60.00');
    await user.click(screen.getByTestId('per-user-budget-save'));

    await waitFor(() => {
      expect(savedBody).toMatchObject({
        enabled: true,
        soft_budget_cents: 2000,
        hard_budget_cents: 6000,
      });
    });

    await user.click(screen.getByTestId('per-user-budget-enabled'));
    expect(screen.getByTestId('per-user-budget-status-pill')).toHaveTextContent('Disabled');
  });

  it('hides mutation controls without billing:admin', async () => {
    renderSection([{ obj: 'billing', act: 'read' }], async () => jsonResponse(makeBudgetPayload()));

    await waitFor(() => {
      expect(screen.getByTestId('per-user-budget-readonly')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('per-user-budget-save')).not.toBeInTheDocument();
  });
});
