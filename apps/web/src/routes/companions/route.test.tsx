import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import type { components } from '@hugo/api-client-ts';
import { WebAppShell } from '../../app/router';
import type { UiBuildInfo } from '../../lib/buildinfo';

type Computer = components['schemas']['Computer'];
type Entitlements = components['schemas']['Entitlements'];

const STUB_BUILD_INFO: UiBuildInfo = {
  version: '0.1.0.10.abc1234',
  baseVersion: '0.1.0',
  build: '10',
  commit: 'abc1234',
  shortHash: 'abc1234',
  buildDate: '2026-12-12T00:00:00Z',
};

const OWNER_PERMISSIONS = [
  'computer:read',
  'computer:write',
  'computer:control',
  'computer:admin',
  'entitlement:read',
  'billing:read',
  'self:read',
  'self:write',
];

const VIEWER_PERMISSIONS = ['computer:read', 'entitlement:read', 'self:read', 'self:write'];

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: status === 204 ? {} : { 'Content-Type': 'application/json' },
  });
}

function makeEntitlements(overrides?: Partial<Entitlements>): Entitlements {
  return {
    account_id: '01J00000000000000000000001',
    plan_id: 'team',
    plan_name: 'Team',
    limits: {
      max_bots: 10,
      max_companions: 3,
      max_always_on: 1,
      allowed_sizes: ['small', 'standard', 'large'],
      allowed_providers: ['e2b', 'fly', 'docker'],
      computer_hours_per_mo: 200,
      max_routines_per_bot: 50,
      inference_credit_usd: 50,
    },
    plan_defaults: {
      max_bots: 10,
      max_companions: 3,
      max_always_on: 1,
      allowed_sizes: ['small', 'standard', 'large'],
      allowed_providers: ['e2b', 'fly', 'docker'],
      computer_hours_per_mo: 200,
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
      computer_hours_used: 4.5,
      routines_max_per_bot: 2,
      inference_credit_used_usd: 1.25,
    },
    overrides: [],
    member_allocations: [],
    ...overrides,
  };
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function renderCompanions(options: {
  fetch: (input: Request) => Promise<Response>;
  permissions?: string[];
  email?: string;
}) {
  const history = createMemoryHistory({ initialEntries: ['/companions'] });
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

describe('WEB-COMPANIONS (S15) /companions', () => {
  it('AC1 & AC2: opens create form with provider/size/region, creates companion (creating -> running), sleeps, wakes, and destroys after confirmation', async () => {
    const user = userEvent.setup();
    let computers: Computer[] = [
      {
        id: 'cmp_seed_1',
        name: 'atlas-box',
        provider: 'e2b',
        size: 'standard',
        region: 'us-east',
        state: 'running',
        role: 'companion',
        always_on: false,
      },
    ];
    let listCallsAfterCreate = 0;
    const idempotencyKeys: string[] = [];
    let capturedCreateBody: Record<string, unknown> = {};

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      const method = input.method.toUpperCase();

      if (url.pathname === '/api/v1/entitlements' && method === 'GET') {
        return jsonResponse(makeEntitlements());
      }
      if (url.pathname === '/api/v1/computers' && method === 'GET') {
        if (computers.some((c) => c.id === 'cmp_new_2')) {
          listCallsAfterCreate += 1;
          if (listCallsAfterCreate >= 2) {
            computers = computers.map((c) =>
              c.id === 'cmp_new_2' ? { ...c, state: 'running' } : c,
            );
          }
        }
        return jsonResponse({ items: computers });
      }
      if (url.pathname === '/api/v1/computers' && method === 'POST') {
        idempotencyKeys.push(input.headers.get('Idempotency-Key') ?? '');
        const body = (await input.json()) as Record<string, unknown>;
        capturedCreateBody = body;
        const created: Computer = {
          id: 'cmp_new_2',
          name: String(body.name ?? 'worker-2'),
          provider: String(body.provider ?? 'fly'),
          size: String(body.size ?? 'large'),
          region: String(body.region ?? 'eu-central'),
          state: 'creating',
          role: String(body.role ?? 'additional'),
          always_on: Boolean(body.always_on),
        };
        computers = [created, ...computers];
        return jsonResponse(created, 200);
      }
      if (url.pathname === '/api/v1/computers/cmp_seed_1/sleep' && method === 'POST') {
        idempotencyKeys.push(input.headers.get('Idempotency-Key') ?? '');
        computers = computers.map((c) =>
          c.id === 'cmp_seed_1' ? { ...c, state: 'stopped' } : c,
        );
        return jsonResponse(computers.find((c) => c.id === 'cmp_seed_1'), 200);
      }
      if (url.pathname === '/api/v1/computers/cmp_seed_1/wake' && method === 'POST') {
        idempotencyKeys.push(input.headers.get('Idempotency-Key') ?? '');
        computers = computers.map((c) =>
          c.id === 'cmp_seed_1' ? { ...c, state: 'running' } : c,
        );
        return jsonResponse(computers.find((c) => c.id === 'cmp_seed_1'), 200);
      }
      if (url.pathname === '/api/v1/computers/cmp_seed_1' && method === 'DELETE') {
        idempotencyKeys.push(input.headers.get('Idempotency-Key') ?? '');
        computers = computers.filter((c) => c.id !== 'cmp_seed_1');
        return jsonResponse(null, 204);
      }
      return jsonResponse({}, 404);
    });

    renderCompanions({ fetch: stubFetch });

    expect(await screen.findByTestId('screen-companions')).toBeInTheDocument();
    expect(await screen.findByText('atlas-box')).toBeInTheDocument();

    // AC1: companion-new opens form with provider, size, region.
    await user.click(screen.getByTestId('companion-new'));
    expect(await screen.findByTestId('companion-create-dialog')).toBeInTheDocument();
    expect(screen.getByTestId('companion-provider-select')).toBeInTheDocument();
    expect(screen.getByTestId('companion-size-select')).toBeInTheDocument();
    expect(screen.getByTestId('companion-region-select')).toBeInTheDocument();

    await user.type(screen.getByTestId('companion-name-input'), 'eu-runner');
    await user.selectOptions(screen.getByTestId('companion-provider-select'), 'fly');
    await user.selectOptions(screen.getByTestId('companion-size-select'), 'large');
    await user.selectOptions(screen.getByTestId('companion-region-select'), 'eu-central');

    // AC2: companion-create lists companion as Creating, then Running upon refresh, sending backend-valid role 'additional'.
    await user.click(screen.getByTestId('companion-create'));
    await waitFor(() => {
      expect(screen.queryByTestId('companion-create-dialog')).not.toBeInTheDocument();
    });
    expect(capturedCreateBody.role).toBe('additional');
    expect(await screen.findByText('eu-runner')).toBeInTheDocument();
    const newCard = screen
      .getAllByTestId('companion-card')
      .find((el) => el.getAttribute('data-computer-id') === 'cmp_new_2')!;
    expect(within(newCard).getByTestId('companion-status-pill')).toHaveTextContent('Creating');

    // Sleep -> Stopped, then Wake -> Running on atlas-box (which also refreshes eu-runner to Running).
    const seedCard = () =>
      screen
        .getAllByTestId('companion-card')
        .find((el) => el.getAttribute('data-computer-id') === 'cmp_seed_1')!;
    expect(within(seedCard()).getByTestId('companion-tools-link')).toBeInTheDocument();
    await user.click(within(seedCard()).getByTestId('companion-sleep'));
    await waitFor(() => {
      expect(within(seedCard()).getByTestId('companion-status-pill')).toHaveTextContent('Stopped');
    });

    await user.click(within(seedCard()).getByTestId('companion-wake'));
    await waitFor(() => {
      expect(within(seedCard()).getByTestId('companion-status-pill')).toHaveTextContent('Running');
    });

    // Verify eu-runner transitioned to Running after refetch.
    await waitFor(() => {
      const updatedNewCard = screen
        .getAllByTestId('companion-card')
        .find((el) => el.getAttribute('data-computer-id') === 'cmp_new_2')!;
      expect(within(updatedNewCard).getByTestId('companion-status-pill')).toHaveTextContent(
        'Running',
      );
    });

    // Destroy requires confirmation dialog; cancelling keeps row, confirming removes it.
    await user.click(within(seedCard()).getByTestId('companion-destroy'));
    expect(await screen.findByTestId('companion-destroy-dialog')).toBeInTheDocument();
    await user.click(screen.getByTestId('companion-destroy-cancel'));
    expect(screen.getByText('atlas-box')).toBeInTheDocument();

    await user.click(within(seedCard()).getByTestId('companion-destroy'));
    await user.click(await screen.findByTestId('companion-destroy-confirm'));
    await waitFor(() => {
      expect(screen.queryByText('atlas-box')).not.toBeInTheDocument();
    });

    // All mutating calls carried Idempotency-Key.
    expect(idempotencyKeys.length).toBeGreaterThanOrEqual(4);
    for (const key of idempotencyKeys) {
      expect(key.length).toBeGreaterThan(8);
    }
  });

  it('AC5 companion-limit: renders limit banner with plan link when quota reached or 402 returned', async () => {
    const user = userEvent.setup();
    const { history } = renderCompanions({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/computers' && input.method === 'GET') {
          return jsonResponse({
            items: [
              {
                id: 'cmp_1',
                name: 'only-box',
                provider: 'e2b',
                size: 'small',
                region: 'us-east',
                state: 'running',
              },
            ],
          });
        }
        if (url.pathname === '/api/v1/entitlements') {
          return jsonResponse(
            makeEntitlements({
              plan_id: 'free',
              plan_name: 'Free',
              limits: {
                max_bots: 1,
                max_companions: 1,
                max_always_on: 0,
                allowed_sizes: ['small'],
                allowed_providers: ['e2b'],
                computer_hours_per_mo: 10,
                max_routines_per_bot: 5,
                inference_credit_usd: 5,
              },
              usage: {
                bots: 1,
                companions: 1,
                managed_companions: 1,
                own_provider_companions: 0,
                local_docker_computers: 0,
                always_on: 0,
                computer_hours_used: 2,
                routines_max_per_bot: 1,
                inference_credit_used_usd: 0.5,
              },
            }),
          );
        }
        return jsonResponse({}, 404);
      },
    });

    const limitBanner = await screen.findByTestId('companion-limit');
    expect(limitBanner).toHaveTextContent('Companion plan limit reached');
    const planLink = screen.getByTestId('companion-plan-link');
    expect(planLink).toHaveAttribute('href', '/portal/plan');
    await user.click(planLink);
    expect(history.location.pathname).toBe('/portal/plan');
  });

  it('AC3: renders loading, empty, 403 error with retry, and offline states cleanly', async () => {
    const user = userEvent.setup();
    let attempt = 0;

    renderCompanions({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/entitlements') {
          return jsonResponse(makeEntitlements());
        }
        if (url.pathname === '/api/v1/computers') {
          attempt += 1;
          if (attempt === 1) {
            return jsonResponse(
              { title: 'Forbidden', status: 403, code: 'forbidden', detail: 'Access denied' },
              403,
            );
          }
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    // Error state renders retry button on HTTP 403.
    const retryBtn = await screen.findByTestId('companions-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);

    // Retry recovers into empty state.
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });

    // Offline event transitions to offline state cleanly.
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC4: hides create, wake, sleep, and destroy actions for viewer@acme.test and forbids users without computer:read', async () => {
    const { unmount } = renderCompanions({
      email: 'viewer@acme.test',
      permissions: VIEWER_PERMISSIONS,
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/entitlements') {
          return jsonResponse(makeEntitlements());
        }
        if (url.pathname === '/api/v1/computers') {
          return jsonResponse({
            items: [
              {
                id: 'cmp_1',
                name: 'read-only-box',
                provider: 'e2b',
                size: 'small',
                region: 'us-east',
                state: 'running',
              },
            ],
          });
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByText('read-only-box')).toBeInTheDocument();
    expect(screen.queryByTestId('companion-new')).not.toBeInTheDocument();
    expect(screen.queryByTestId('companion-sleep')).not.toBeInTheDocument();
    expect(screen.queryByTestId('companion-wake')).not.toBeInTheDocument();
    expect(screen.queryByTestId('companion-destroy')).not.toBeInTheDocument();
    expect(screen.queryByTestId('companion-tools-link')).not.toBeInTheDocument();
    unmount();

    // Visitor without computer:read sees shell-forbidden.
    renderCompanions({
      email: 'viewer@acme.test',
      permissions: ['self:read'],
      fetch: async () => jsonResponse({ items: [] }),
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
  });

  it('AC6: renders visible text status labels and mounts loading state cleanly before data resolves', async () => {
    let resolveComputers!: (resp: Response) => void;
    const pending = new Promise<Response>((resolve) => {
      resolveComputers = resolve;
    });

    renderCompanions({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/entitlements') {
          return jsonResponse(makeEntitlements());
        }
        if (url.pathname === '/api/v1/computers') {
          return pending;
        }
        return jsonResponse({}, 404);
      },
    });

    await waitFor(() => {
      expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    });
    resolveComputers(
      jsonResponse({
        items: [
          {
            id: 'cmp_lbl',
            name: 'labeled-box',
            provider: 'e2b',
            size: 'small',
            region: 'us-east',
            state: 'running',
          },
        ],
      }),
    );
    expect(await screen.findByTestId('companion-status-pill')).toHaveTextContent('Running');
  });
});
