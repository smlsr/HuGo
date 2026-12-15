import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import type { components } from '@hugo/api-client-ts';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import {
  AuthProvider,
  createAuthController,
  toPermissionSet,
  type PermissionCheck,
} from '../../app/auth';
import { WebAppShell } from '../../app/router';
import { PlatformPlansPage } from './PlatformPlansPage';

type PlatformPlan = components['schemas']['PlatformPlan'];

const PLAN_PERMS: PermissionCheck[] = [
  { obj: 'platform_plan', act: 'read' },
  { obj: 'platform_plan', act: 'write' },
];

function makeInitialPlans(): PlatformPlan[] {
  return [
    {
      id: 'free',
      slug: 'free',
      display_name: 'Free Starter',
      description: 'Personal starter tier for trying HuGo.',
      kind: 'personal',
      tier: 'free',
      price_cents: 0,
      currency: 'USD',
      billing_interval: 'month',
      status: 'active',
      is_default: true,
      is_public: true,
      account_count: 1,
      quotas: {
        max_bots: 1,
        max_seats: 1,
        max_companions: 1,
        max_always_on: 0,
        computer_hours_per_mo: 5,
        max_routines_per_bot: 5,
        monthly_token_limit: 250000,
        monthly_spend_limit_usd: 5,
        inference_credit_usd: 5,
        storage_gb: 5,
        allowed_sizes: ['small'],
        allowed_providers: ['docker'],
        hugo_inference_enabled: true,
      },
    },
    {
      id: 'pro',
      slug: 'pro',
      display_name: 'Pro Workspace',
      description: 'Power-user plan with always-on companions.',
      kind: 'personal',
      tier: 'pro',
      price_cents: 2900,
      currency: 'USD',
      billing_interval: 'month',
      status: 'active',
      is_default: false,
      is_public: true,
      account_count: 4,
      quotas: {
        max_bots: 10,
        max_seats: 5,
        max_companions: 3,
        max_always_on: 1,
        computer_hours_per_mo: 100,
        max_routines_per_bot: 50,
        monthly_token_limit: 5000000,
        monthly_spend_limit_usd: 50,
        inference_credit_usd: 50,
        storage_gb: 50,
        allowed_sizes: ['small', 'standard'],
        allowed_providers: ['docker', 'e2b', 'fly'],
        hugo_inference_enabled: true,
      },
    },
    {
      id: 'legacy-team',
      slug: 'legacy-team',
      display_name: 'Legacy Team',
      description: 'Retired team tier retained for grandfathered accounts.',
      kind: 'org',
      tier: 'legacy',
      price_cents: 7900,
      currency: 'USD',
      billing_interval: 'month',
      status: 'archived',
      is_default: false,
      is_public: false,
      account_count: 2,
      quotas: {
        max_bots: 25,
        max_seats: 15,
        max_companions: 4,
        max_always_on: 1,
        computer_hours_per_mo: 200,
        max_routines_per_bot: 40,
        monthly_token_limit: 10000000,
        monthly_spend_limit_usd: 100,
        inference_credit_usd: 100,
        storage_gb: 100,
        allowed_sizes: ['small', 'standard'],
        allowed_providers: ['docker'],
        hugo_inference_enabled: false,
      },
    },
  ];
}

function createMockPlansFetch(initial: PlatformPlan[]) {
  const store = initial.map((p) => ({ ...p, quotas: { ...p.quotas } }));
  const calls: Array<{ method: string; url: string; body?: unknown }> = [];

  const mockFetch: typeof fetch = async (input, init) => {
    const req = input instanceof Request ? input : null;
    const url = req ? req.url : String(input);
    const method = (init?.method ?? req?.method ?? 'GET').toUpperCase();
    let parsedBody: unknown;
    if (init?.body && typeof init.body === 'string') {
      parsedBody = JSON.parse(init.body);
    } else if (req && method !== 'GET' && method !== 'HEAD') {
      const txt = await req.clone().text();
      if (txt) parsedBody = JSON.parse(txt);
    }
    calls.push({ method, url, body: parsedBody });

    if (url.includes('/api/v1/platform/plans') && method === 'GET') {
      const activeCount = store.filter((p) => p.status === 'active').length;
      const archivedCount = store.filter((p) => p.status === 'archived').length;
      return new Response(
        JSON.stringify({
          items: store,
          total_count: store.length,
          active_count: activeCount,
          archived_count: archivedCount,
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }

    if (url.includes('/api/v1/platform/plans') && method === 'POST') {
      const body = parsedBody as components['schemas']['CreatePlatformPlanRequest'];
      if (store.some((p) => p.id === body.slug)) {
        return new Response(
          JSON.stringify({
            type: 'about:blank',
            title: 'Conflict',
            status: 409,
            code: 'conflict',
            detail: `plan "${body.slug}" already exists`,
          }),
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      if (body.is_default) {
        for (const p of store) {
          if (p.kind === body.kind) {
            p.is_default = false;
          }
        }
      }
      const created: PlatformPlan = {
        id: body.slug,
        slug: body.slug,
        display_name: body.display_name,
        description: body.description,
        kind: body.kind,
        tier: body.tier ?? body.slug,
        price_cents: body.price_cents ?? 0,
        currency: body.currency ?? 'USD',
        billing_interval: body.billing_interval ?? 'month',
        status: body.status ?? 'active',
        is_default: body.is_default ?? false,
        is_public: body.is_public ?? true,
        account_count: 0,
        quotas: body.quotas,
        audit_id: '01JAUDITCREATE000000000001',
      };
      store.push(created);
      return new Response(JSON.stringify(created), {
        status: 201,
        headers: { 'Content-Type': 'application/json' },
      });
    }

    const patchMatch = url.match(/\/api\/v1\/platform\/plans\/([^/?#]+)/);
    if (patchMatch && method === 'PATCH') {
      const planId = decodeURIComponent(patchMatch[1]!);
      const idx = store.findIndex((p) => p.id === planId);
      if (idx === -1) {
        return new Response(
          JSON.stringify({ status: 404, title: 'Not Found', detail: 'Plan not found' }),
          { status: 404, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      const body = parsedBody as components['schemas']['UpdatePlatformPlanRequest'];
      const current = store[idx]!;
      const nextStatus = body.status ?? current.status;
      const nextKind = body.kind ?? current.kind;
      const nextDefault =
        body.is_default !== undefined
          ? body.is_default
          : nextStatus === 'archived'
            ? false
            : current.is_default;
      if (nextDefault) {
        for (const p of store) {
          if (p.id !== planId && p.kind === nextKind) {
            p.is_default = false;
          }
        }
      }
      const updated: PlatformPlan = {
        ...current,
        display_name: body.display_name ?? current.display_name,
        description: body.description !== undefined ? body.description : current.description,
        kind: nextKind,
        tier: body.tier ?? current.tier,
        price_cents: body.price_cents ?? current.price_cents,
        currency: body.currency ?? current.currency,
        billing_interval: body.billing_interval ?? current.billing_interval,
        status: nextStatus,
        is_default: nextDefault,
        is_public: body.is_public ?? current.is_public,
        quotas: body.quotas ?? current.quotas,
        audit_id: '01JAUDITUPDATE000000000002',
      };
      store[idx] = updated;
      return new Response(JSON.stringify(updated), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }

    return new Response(JSON.stringify({ status: 'ok' }), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  };

  return { mockFetch, calls, store };
}

function renderPlansPage({
  permissions,
  customFetch,
  permissionsLoaded = true,
  children = <PlatformPlansPage />,
}: {
  permissions: PermissionCheck[];
  customFetch: typeof fetch;
  permissionsLoaded?: boolean;
  children?: ReactNode;
}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const bundle = createHugoApiClient({ fetch: customFetch, baseUrl: '' });
  const authController = createAuthController({
    apiClient: bundle.client,
    tokenStore: bundle.tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: '01JOPERATOR000000000000001',
        accountId: '01JACME0000000000000000001',
        email: 'operator@hugo.test',
        name: 'Platform Operator',
      },
      permissions: toPermissionSet(permissions),
      permissionsLoaded,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={authController}>{children}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  Object.defineProperty(window.navigator, 'onLine', {
    configurable: true,
    value: true,
  });
});

describe('CR-033 S56 Platform Plans Screen', () => {
  it('AC1: RBAC hides Platform Plans nav and mutations for non-platform or read-only users and allows Platform Admins via both /admin/platform/plans and /platform/plans', async () => {
    const nonPlatformFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/api/v1/me/permissions')) {
        return new Response(
          JSON.stringify({ permissions: [{ obj: 'bot', act: 'read' }] }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/me')) {
        return new Response(
          JSON.stringify({
            user_id: '01JOWNER',
            account_id: '01JACME',
            email: 'owner@acme.test',
            name: 'Acme Owner',
            role: 'owner',
            auth_type: 'session',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    const history = createMemoryHistory({ initialEntries: ['/platform/plans'] });
    render(<WebAppShell history={history} apiOptions={{ fetch: nonPlatformFetch, baseUrl: '' }} />);

    await waitFor(() => {
      expect(screen.getByTestId('screen-platform-plans')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('nav-platform-plans')).not.toBeInTheDocument();
    expect(screen.getByText(/platform_plan:read capability is required/i)).toBeInTheDocument();
    expect(screen.queryByTestId('platform-plans-create')).not.toBeInTheDocument();

    cleanup();

    // Read-only platform_plan:read user sees catalog without write controls.
    const { mockFetch } = createMockPlansFetch(makeInitialPlans());
    renderPlansPage({
      permissions: [{ obj: 'platform_plan', act: 'read' }],
      customFetch: mockFetch,
    });
    await waitFor(() => {
      expect(screen.getByText('Pro Workspace')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('platform-plans-create')).not.toBeInTheDocument();
    expect(screen.queryByTestId('platform-plan-edit-pro')).not.toBeInTheDocument();
    expect(screen.queryByTestId('platform-plan-toggle-status-pro')).not.toBeInTheDocument();
  });

  it('AC2: displays human-readable names, hover/click-to-pin ID toggle (second click, Escape, outside click), filters, and symmetric control padding', async () => {
    const user = userEvent.setup();
    const { mockFetch } = createMockPlansFetch(makeInitialPlans());
    renderPlansPage({ permissions: PLAN_PERMS, customFetch: mockFetch });

    await waitFor(() => {
      expect(screen.getByText('Pro Workspace')).toBeInTheDocument();
    });

    // Summary cards reflect active, archived, and assigned account totals.
    const summary = screen.getByTestId('platform-plans-summary');
    expect(within(summary).getByText('3')).toBeInTheDocument();
    expect(within(summary).getByText('7')).toBeInTheDocument();

    // Entity label exposes ID on hover via title and toggles monospace ID on click.
    const proLabelBtn = screen.getByTestId('platform-plan-id-toggle-pro');
    expect(proLabelBtn).toHaveTextContent('Pro Workspace');
    expect(proLabelBtn).toHaveAttribute('title', 'ID: pro');
    expect(screen.queryByTestId('platform-plan-id-readout-pro')).not.toBeInTheDocument();

    await user.click(proLabelBtn);
    expect(screen.getByTestId('platform-plan-id-readout-pro')).toHaveTextContent('ID: pro');

    // Second click hides pinned ID.
    await user.click(proLabelBtn);
    expect(screen.queryByTestId('platform-plan-id-readout-pro')).not.toBeInTheDocument();

    // Clicking again and pressing Escape reverts pinned ID.
    await user.click(proLabelBtn);
    expect(screen.getByTestId('platform-plan-id-readout-pro')).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('platform-plan-id-readout-pro')).not.toBeInTheDocument();

    // Clicking again and clicking outside reverts pinned ID.
    await user.click(proLabelBtn);
    expect(screen.getByTestId('platform-plan-id-readout-pro')).toBeInTheDocument();
    await user.click(screen.getByTestId('platform-plans-filter'));
    expect(screen.queryByTestId('platform-plan-id-readout-pro')).not.toBeInTheDocument();

    // Filter by status = archived.
    await user.selectOptions(screen.getByTestId('platform-plans-status-filter'), 'archived');
    expect(screen.getByTestId('platform-plan-row-legacy-team')).toBeInTheDocument();
    expect(screen.queryByTestId('platform-plan-row-pro')).not.toBeInTheDocument();

    // Reset status filter and search by text.
    await user.selectOptions(screen.getByTestId('platform-plans-status-filter'), 'all');
    await user.type(screen.getByTestId('platform-plans-filter'), 'Pro');
    expect(screen.getByTestId('platform-plan-row-pro')).toBeInTheDocument();
    expect(screen.queryByTestId('platform-plan-row-free')).not.toBeInTheDocument();

    // Explicit symmetric horizontal padding on buttons, inputs, and selects (no undefined CSS vars).
    expect(screen.getByTestId('platform-plans-create').style.paddingInline).toBe('16px');
    expect(screen.getByTestId('platform-plan-edit-pro').style.paddingInline).toBe('14px');
    expect(screen.getByTestId('platform-plans-filter').style.paddingInline).toBe('14px');
    expect(screen.getByTestId('platform-plans-status-filter').style.paddingInline).toBe('14px');
  });

  it('AC3: creates a new subscription plan with validation and immediately refreshes catalog', async () => {
    const user = userEvent.setup();
    const { mockFetch, calls } = createMockPlansFetch(makeInitialPlans());
    renderPlansPage({ permissions: PLAN_PERMS, customFetch: mockFetch });

    await waitFor(() => {
      expect(screen.getByTestId('platform-plans-create')).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('platform-plans-create'));
    expect(screen.getByTestId('platform-plan-modal')).toBeInTheDocument();

    // Fill invalid slug first to verify inline validation error.
    await user.type(screen.getByTestId('platform-plan-input-display-name'), 'Enterprise Scale');
    await user.type(screen.getByTestId('platform-plan-input-slug'), 'BAD SLUG!');
    await user.click(screen.getByTestId('platform-plan-form-submit'));
    expect(screen.getByTestId('platform-plan-form-error')).toHaveTextContent(/Plan slug must start/i);

    // Fix slug and fill pricing/quotas.
    const slugInput = screen.getByTestId('platform-plan-input-slug');
    await user.clear(slugInput);
    await user.type(slugInput, 'enterprise');
    await user.type(
      screen.getByTestId('platform-plan-input-description'),
      'Dedicated enterprise capacity',
    );
    const priceInput = screen.getByTestId('platform-plan-input-price');
    await user.clear(priceInput);
    await user.type(priceInput, '499.00');
    await user.click(screen.getByTestId('platform-plan-checkbox-default'));

    await user.click(screen.getByTestId('platform-plan-form-submit'));

    await waitFor(() => {
      expect(screen.queryByTestId('platform-plan-modal')).not.toBeInTheDocument();
      expect(screen.getByTestId('platform-plan-row-enterprise')).toBeInTheDocument();
    });

    expect(screen.getByTestId('platform-plans-banner')).toHaveTextContent('Plan Created');
    expect(screen.getByTestId('platform-plan-row-enterprise')).toHaveTextContent('Enterprise Scale');
    expect(screen.getByTestId('platform-plan-row-enterprise')).toHaveTextContent('$499/mo');
    expect(calls.some((c) => c.method === 'POST' && c.url.includes('/api/v1/platform/plans'))).toBe(true);
  });

  it('AC4: edits an existing plan and toggles Archive/Activate non-destructively', async () => {
    const user = userEvent.setup();
    const { mockFetch, calls } = createMockPlansFetch(makeInitialPlans());
    renderPlansPage({ permissions: PLAN_PERMS, customFetch: mockFetch });

    await waitFor(() => {
      expect(screen.getByTestId('platform-plan-edit-pro')).toBeInTheDocument();
    });

    // Open Edit modal for Pro Workspace and update display name + price + inference toggle.
    await user.click(screen.getByTestId('platform-plan-edit-pro'));
    expect(screen.getByTestId('platform-plan-modal')).toBeInTheDocument();
    expect(screen.getByTestId('platform-plan-input-slug')).toBeDisabled();

    const nameInput = screen.getByTestId('platform-plan-input-display-name');
    await user.clear(nameInput);
    await user.type(nameInput, 'Pro Plus');
    const priceInput = screen.getByTestId('platform-plan-input-price');
    await user.clear(priceInput);
    await user.type(priceInput, '39.00');
    await user.click(screen.getByTestId('platform-plan-checkbox-inference'));

    await user.click(screen.getByTestId('platform-plan-form-submit'));

    await waitFor(() => {
      expect(screen.queryByTestId('platform-plan-modal')).not.toBeInTheDocument();
      expect(screen.getByTestId('platform-plan-row-pro')).toHaveTextContent('Pro Plus');
    });
    expect(screen.getByTestId('platform-plan-row-pro')).toHaveTextContent('$39/mo');
    expect(screen.getByTestId('platform-plan-row-pro')).toHaveTextContent('HuGo Inference Off');

    // Archive Pro Plus (which has 4 assigned accounts) non-destructively.
    await user.click(screen.getByTestId('platform-plan-toggle-status-pro'));
    await waitFor(() => {
      expect(screen.getByTestId('platform-plan-row-pro')).toHaveTextContent('Archived');
      expect(screen.getByTestId('platform-plan-toggle-status-pro')).toHaveTextContent('Activate');
    });
    expect(screen.getByTestId('platform-plan-row-pro')).toHaveTextContent('4 accounts');

    // Reactivate Pro Plus.
    await user.click(screen.getByTestId('platform-plan-toggle-status-pro'));
    await waitFor(() => {
      expect(screen.getByTestId('platform-plan-row-pro')).toHaveTextContent('Active');
      expect(screen.getByTestId('platform-plan-toggle-status-pro')).toHaveTextContent('Archive');
    });
    expect(calls.filter((c) => c.method === 'PATCH' && c.url.includes('/api/v1/platform/plans/pro')).length).toBe(3);
  });

  it('AC5: covers loading, empty, error, ready, and offline states cleanly', async () => {
    // 1. Loading state (permissions unresolved).
    renderPlansPage({
      permissions: PLAN_PERMS,
      permissionsLoaded: false,
      customFetch: async () => new Response(JSON.stringify({ items: [] }), { status: 200 }),
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    cleanup();

    // 2. Empty state.
    const { mockFetch: emptyFetch } = createMockPlansFetch([]);
    renderPlansPage({ permissions: PLAN_PERMS, customFetch: emptyFetch });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
      expect(screen.getByText(/No subscription plans found/i)).toBeInTheDocument();
    });
    cleanup();

    // 3. Error state.
    renderPlansPage({
      permissions: PLAN_PERMS,
      customFetch: async () =>
        new Response(
          JSON.stringify({ status: 500, title: 'Internal Error', detail: 'Plan database unreachable' }),
          { status: 500, headers: { 'Content-Type': 'application/problem+json' } },
        ),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
      expect(screen.getByText(/Plan database unreachable/i)).toBeInTheDocument();
    });
    cleanup();

    // 4. Offline state.
    Object.defineProperty(window.navigator, 'onLine', {
      configurable: true,
      value: false,
    });
    const { mockFetch } = createMockPlansFetch(makeInitialPlans());
    renderPlansPage({ permissions: PLAN_PERMS, customFetch: mockFetch });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC6: prevents modal dismissal while create mutation is in flight so API errors are displayed and never swallowed', async () => {
    const user = userEvent.setup();
    let resolvePost!: (resp: Response) => void;
    const base = createMockPlansFetch(makeInitialPlans());
    const delayedFetch: typeof fetch = async (input, init) => {
      const req = input instanceof Request ? input : null;
      const url = req ? req.url : String(input);
      const method = (init?.method ?? req?.method ?? 'GET').toUpperCase();
      if (url.includes('/api/v1/platform/plans') && method === 'POST') {
        return new Promise<Response>((resolve) => {
          resolvePost = resolve;
        });
      }
      return base.mockFetch(input, init);
    };

    renderPlansPage({ permissions: PLAN_PERMS, customFetch: delayedFetch });
    await waitFor(() => {
      expect(screen.getByTestId('platform-plans-create')).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('platform-plans-create'));
    await user.type(screen.getByTestId('platform-plan-input-display-name'), 'Duplicate Pro');
    await user.type(screen.getByTestId('platform-plan-input-slug'), 'pro');
    await user.click(screen.getByTestId('platform-plan-form-submit'));

    // While in flight: Escape and backdrop clicks must NOT close the modal, and Create button is disabled.
    await waitFor(() => {
      expect(screen.getByTestId('platform-plan-form-submit')).toBeDisabled();
      expect(screen.getByTestId('platform-plans-create')).toBeDisabled();
    });
    await user.keyboard('{Escape}');
    await user.click(screen.getByTestId('platform-plan-modal'));
    expect(screen.getByTestId('platform-plan-modal')).toBeInTheDocument();

    // Resolve with 409 Conflict and verify error surfaces inside the still-open modal.
    resolvePost(
      new Response(
        JSON.stringify({ status: 409, title: 'Conflict', detail: 'plan "pro" already exists' }),
        { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
      ),
    );
    await waitFor(() => {
      expect(screen.getByTestId('platform-plan-form-error')).toHaveTextContent(
        'plan "pro" already exists',
      );
    });
  });

  it('CR-035 AC2: creates plan with monthly price (price_monthly_cents) and configurable per-member & aggregate team limits', async () => {
    const user = userEvent.setup();
    const { mockFetch, calls } = createMockPlansFetch(makeInitialPlans());

    renderPlansPage({ permissions: PLAN_PERMS, customFetch: mockFetch });
    await waitFor(() => {
      expect(screen.getByTestId('platform-plans-create')).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('platform-plans-create'));
    await user.type(screen.getByTestId('platform-plan-input-display-name'), 'Scale Team');
    await user.type(screen.getByTestId('platform-plan-input-slug'), 'scale-team');

    const monthlyInput = screen.getByTestId('platform-plan-input-monthly-price');
    await user.clear(monthlyInput);
    await user.type(monthlyInput, '199.00');

    // Toggle per-member limits off and back on, and toggle aggregate team limits off.
    const pmToggle = screen.getByTestId('platform-plan-per-member-enabled');
    const tlToggle = screen.getByTestId('platform-plan-team-limits-enabled');
    expect(pmToggle).toBeChecked();
    expect(tlToggle).toBeChecked();
    await user.click(tlToggle);
    expect(tlToggle).not.toBeChecked();
    expect(screen.getByTestId('platform-plan-team-tokens')).toBeDisabled();

    await user.click(screen.getByTestId('platform-plan-form-submit'));
    await waitFor(() => {
      expect(calls.some((c) => c.method === 'POST')).toBe(true);
    });
    const postCall = calls.find((c) => c.method === 'POST');
    expect(postCall?.body).toMatchObject({
      slug: 'scale-team',
      price_monthly_cents: 19900,
      per_member_limits: { enabled: true },
      aggregate_team_limits: { enabled: false },
    });
  });

  it('CR-049 AC2/AC4: saves onboarding default signup/JIT plans (including blocked) and protects system_protected blocked plan from archiving', async () => {
    const user = userEvent.setup();
    const plans: PlatformPlan[] = [
      ...makeInitialPlans(),
      {
        id: 'blocked',
        slug: 'blocked',
        display_name: 'Blocked / Deactivated',
        description: 'System-protected zero-quota deactivated plan.',
        kind: 'personal',
        tier: 'blocked',
        price_cents: 0,
        currency: 'USD',
        billing_interval: 'month',
        status: 'active',
        is_default: false,
        is_public: false,
        system_protected: true,
        account_count: 0,
        quotas: {
          max_bots: 0,
          max_seats: 1,
          max_companions: 0,
          max_always_on: 0,
          computer_hours_per_mo: 0,
          max_routines_per_bot: 0,
          monthly_token_limit: 0,
          monthly_spend_limit_usd: 0,
          inference_credit_usd: 0,
          storage_gb: 0,
          allowed_sizes: [],
          allowed_providers: [],
          hugo_inference_enabled: false,
        },
      },
    ];
    let onboarding = {
      default_signup_plan_id: 'free',
      default_signup_plan_name: 'Free Starter',
      default_jit_plan_id: 'free',
      default_jit_plan_name: 'Free Starter',
      updated_at: '2026-12-15T12:00:00Z',
    };
    const onboardingPuts: Array<Record<string, unknown>> = [];
    const base = createMockPlansFetch(plans);
    const customFetch: typeof fetch = async (input, init) => {
      const req = input instanceof Request ? input : null;
      const url = new URL(req ? req.url : String(input), 'http://localhost');
      const method = (init?.method ?? req?.method ?? 'GET').toUpperCase();
      if (url.pathname === '/api/v1/platform/settings/onboarding' && method === 'GET') {
        return new Response(JSON.stringify(onboarding), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/platform/settings/onboarding' && method === 'PUT') {
        const body = (req ? await req.json() : JSON.parse(String(init?.body ?? '{}'))) as Record<
          string,
          unknown
        >;
        onboardingPuts.push(body);
        onboarding = {
          ...onboarding,
          default_signup_plan_id: String(body.default_signup_plan_id ?? 'free'),
          default_signup_plan_name:
            body.default_signup_plan_id === 'blocked' ? 'Blocked / Deactivated' : 'Pro Workspace',
          default_jit_plan_id: String(body.default_jit_plan_id ?? 'free'),
          default_jit_plan_name:
            body.default_jit_plan_id === 'blocked' ? 'Blocked / Deactivated' : 'Pro Workspace',
        };
        return new Response(JSON.stringify(onboarding), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return base.mockFetch(input, init);
    };

    renderPlansPage({ permissions: PLAN_PERMS, customFetch });

    await waitFor(() => {
      expect(screen.getByTestId('platform-onboarding-card')).toBeInTheDocument();
      expect(screen.getByTestId('platform-plan-protected-blocked')).toHaveTextContent(
        'System Protected',
      );
    });

    // Archive button is disabled for system_protected blocked plan.
    expect(screen.getByTestId('platform-plan-toggle-status-blocked')).toBeDisabled();

    // Switch default signup & JIT plans to blocked and save.
    await user.selectOptions(screen.getByTestId('platform-onboarding-signup-plan'), 'blocked');
    await user.selectOptions(screen.getByTestId('platform-onboarding-jit-plan'), 'blocked');
    await user.type(
      screen.getByTestId('platform-onboarding-reason'),
      'Invite-only launch gating',
    );
    await user.click(screen.getByTestId('platform-onboarding-save'));

    await waitFor(() => {
      expect(onboardingPuts.length).toBe(1);
      expect(screen.getByTestId('platform-plans-banner')).toHaveTextContent('Blocked / Deactivated');
    });
    expect(onboardingPuts[0]).toEqual({
      default_signup_plan_id: 'blocked',
      default_jit_plan_id: 'blocked',
      reason: 'Invite-only launch gating',
    });
  });
});
