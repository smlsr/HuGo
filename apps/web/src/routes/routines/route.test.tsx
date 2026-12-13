// Tests for WEB-ROUTINES (S11: Routines)
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import { RoutinesRoute } from './route';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  });
}

const OWNER_PERMS = [
  { obj: 'bot', act: 'read' },
  { obj: 'routine', act: 'read' },
  { obj: 'routine', act: 'write' },
];

const VIEWER_PERMS = [
  { obj: 'bot', act: 'read' },
  { obj: 'routine', act: 'read' },
];

function renderRoutines(
  fetchImpl: typeof fetch,
  permissions: Array<{ obj: string; act: string }> = OWNER_PERMS,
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
          <RoutinesRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('WEB-ROUTINES S11 Routines', () => {
  it('AC1: exercises routine-new, trigger-add, routine-save (next 3 fire times), routine-pause, routine-run-now, and webhook-rotate', async () => {
    const user = userEvent.setup();
    const idempotencyKeys: string[] = [];

    const bots = [{ id: 'bot_atlas', name: 'atlas', status: 'online' }];
    const routines: Array<Record<string, unknown>> = [
      {
        id: 'rtn_morning',
        bot_id: 'bot_atlas',
        name: 'morning-brief',
        instruction: 'Send the morning summary.',
        enabled: true,
        version: 1,
        workflow_mode: 'single',
        triggers: [
          { kind: 'schedule', spec: { cron: '0 9 * * 1-5', tz: 'America/New_York' } },
        ],
      },
    ];
    const runsByRoutine: Record<string, Array<Record<string, unknown>>> = {
      rtn_morning: [],
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      const idem = req.headers.get('Idempotency-Key');
      if (idem) idempotencyKeys.push(idem);

      if (url.pathname === '/api/v1/bots' && method === 'GET') {
        return jsonResponse({ items: bots });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines' && method === 'GET') {
        return jsonResponse({ items: routines });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        const created = {
          id: 'rtn_new_1',
          bot_id: 'bot_atlas',
          version: 1,
          enabled: true,
          ...body,
        };
        routines.push(created);
        runsByRoutine.rtn_new_1 = [];
        return jsonResponse(created, 200);
      }
      if (url.pathname.match(/^\/api\/v1\/routines\/[^/]+$/) && method === 'GET') {
        const id = url.pathname.split('/').pop()!;
        const found = routines.find((r) => r.id === id);
        return found ? jsonResponse(found) : jsonResponse({ detail: 'not found' }, 404);
      }
      if (url.pathname.match(/^\/api\/v1\/routines\/[^/]+$/) && method === 'PATCH') {
        const id = url.pathname.split('/').pop()!;
        const body = (await req.json()) as Record<string, unknown>;
        const idx = routines.findIndex((r) => r.id === id);
        if (idx >= 0) {
          routines[idx] = { ...routines[idx], ...body, version: Number(routines[idx].version ?? 1) + 1 };
          return jsonResponse(routines[idx]);
        }
        return jsonResponse({ detail: 'not found' }, 404);
      }
      if (url.pathname.match(/^\/api\/v1\/routines\/[^/]+\/run$/) && method === 'POST') {
        const id = url.pathname.split('/')[4]!;
        const run = {
          id: 'run_001',
          routine_id: id,
          fire_id: 'fire_manual_001',
          status: 'dispatched',
          scheduled_at: '2026-12-14T09:00:00Z',
        };
        runsByRoutine[id] = [run, ...(runsByRoutine[id] ?? [])];
        return jsonResponse(run, 200);
      }
      if (url.pathname.match(/^\/api\/v1\/routines\/[^/]+\/runs$/) && method === 'GET') {
        const id = url.pathname.split('/')[4]!;
        return jsonResponse({ items: runsByRoutine[id] ?? [] });
      }
      if (url.pathname.match(/^\/api\/v1\/routines\/[^/]+\/webhook$/) && method === 'GET') {
        const id = url.pathname.split('/')[4]!;
        return jsonResponse({
          id: 'whk_001',
          routine_id: id,
          url: '/api/v1/hooks/whk_001',
          signature_header: 'X-Hugo-Signature',
          created_at: '2026-12-12T00:00:00Z',
        });
      }
      if (url.pathname.match(/^\/api\/v1\/routines\/[^/]+\/webhook:rotate$/) && method === 'POST') {
        const id = url.pathname.split('/')[4]!;
        return jsonResponse({
          id: 'whk_001',
          routine_id: id,
          url: '/api/v1/hooks/whk_001',
          secret: 'whsec_rotated_secret_once_999',
          signature_header: 'X-Hugo-Signature',
        });
      }
      return jsonResponse({ detail: `unhandled ${method} ${url.pathname}` }, 404);
    });

    renderRoutines(fetchMock as unknown as typeof fetch);

    expect(await screen.findByTestId('screen-routines')).toBeInTheDocument();
    const list = await screen.findByTestId('routines-list');
    expect(within(list).getByText('morning-brief')).toBeInTheDocument();

    // 1. routine-new + trigger-add + routine-save -> lists routine with next three fire times
    await user.click(screen.getByTestId('routine-new'));
    expect(screen.getByTestId('routine-editor')).toBeInTheDocument();
    expect(screen.getAllByTestId('routine-trigger-row')).toHaveLength(1);

    await user.click(screen.getByTestId('trigger-add'));
    expect(screen.getAllByTestId('routine-trigger-row')).toHaveLength(2);

    await user.type(screen.getByTestId('routine-name-input'), 'weekly-digest');
    await user.type(screen.getByTestId('routine-instruction-input'), 'Post weekly metrics.');
    await user.click(screen.getByTestId('routine-save'));

    expect(await within(screen.getByTestId('routines-list')).findByText('weekly-digest')).toBeInTheDocument();
    const fireBoxes = screen.getAllByTestId('routine-next-fires');
    expect(fireBoxes.length).toBeGreaterThanOrEqual(2);
    expect(within(fireBoxes[fireBoxes.length - 1]!).getAllByRole('listitem')).toHaveLength(3);

    // 2. routine-pause -> routine paused
    await user.click(screen.getByTestId('routine-pause'));
    await waitFor(() => {
      expect(screen.getAllByText('Paused').length).toBeGreaterThan(0);
    });

    // 3. routine-run-now -> run appears in history
    await user.click(screen.getByTestId('routine-run-now'));
    const runsList = await screen.findByTestId('routine-runs-list');
    expect(within(runsList).getByText(/fire_manual_001/)).toBeInTheDocument();

    // 4. webhook-rotate -> new secret shown once, then dismissible
    await user.click(screen.getByTestId('webhook-rotate'));
    expect(await screen.findByTestId('webhook-secret-once')).toBeInTheDocument();
    expect(screen.getByTestId('webhook-secret-value')).toHaveTextContent(
      'whsec_rotated_secret_once_999',
    );
    await user.click(screen.getByTestId('webhook-secret-dismiss'));
    expect(screen.queryByTestId('webhook-secret-once')).not.toBeInTheDocument();

    // Verify Idempotency-Key attached on mutations (create, pause, run-now, webhook-rotate)
    expect(idempotencyKeys.length).toBeGreaterThanOrEqual(4);
  });

  it('AC2: hides routine write clickables when getMyPermissions omits routine:write', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines') {
        return jsonResponse({
          items: [
            {
              id: 'rtn_morning',
              bot_id: 'bot_atlas',
              name: 'morning-brief',
              enabled: true,
              triggers: [{ kind: 'schedule', spec: { cron: '0 9 * * 1-5' } }],
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/routines/rtn_morning') {
        return jsonResponse({
          id: 'rtn_morning',
          bot_id: 'bot_atlas',
          name: 'morning-brief',
          enabled: true,
        });
      }
      if (url.pathname === '/api/v1/routines/rtn_morning/runs') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/routines/rtn_morning/webhook') {
        return jsonResponse({ id: 'whk_1', routine_id: 'rtn_morning' });
      }
      return jsonResponse({}, 404);
    });

    renderRoutines(fetchMock as unknown as typeof fetch, VIEWER_PERMS);

    const list = await screen.findByTestId('routines-list');
    expect(within(list).getByText('morning-brief')).toBeInTheDocument();
    expect(screen.queryByTestId('routine-new')).not.toBeInTheDocument();
    expect(screen.queryByTestId('routine-pause')).not.toBeInTheDocument();
    expect(screen.queryByTestId('routine-run-now')).not.toBeInTheDocument();
    expect(screen.queryByTestId('webhook-rotate')).not.toBeInTheDocument();
  });

  it('AC3: renders empty, 403 error with Retry, and 503 offline states without unhandled exceptions', async () => {
    // Empty state
    const emptyFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const emptyView = renderRoutines(emptyFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(emptyView.container.querySelector('[data-state="empty"]')).not.toBeNull();
    });
    cleanup();

    // Error state (HTTP 403) with Retry
    let attempts = 0;
    const errorFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines') {
        attempts += 1;
        return jsonResponse(
          { title: 'Forbidden', detail: 'Missing routine:read permission.' },
          403,
        );
      }
      return jsonResponse({}, 404);
    });

    const user = userEvent.setup();
    const errView = renderRoutines(errorFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(errView.container.querySelector('[data-state="error"]')).not.toBeNull();
    });
    expect(screen.getByText(/Missing routine:read permission/)).toBeInTheDocument();
    await user.click(screen.getByTestId('routines-retry'));
    await waitFor(() => {
      expect(attempts).toBeGreaterThanOrEqual(2);
    });
    cleanup();

    // Offline state (503 bot_offline)
    const offlineFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines') {
        return jsonResponse(
          { code: 'bot_offline', detail: 'Bot device is offline.' },
          503,
        );
      }
      return jsonResponse({}, 404);
    });

    const offlineView = renderRoutines(offlineFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(offlineView.container.querySelector('[data-state="offline"]')).not.toBeNull();
    });
  });

  it('AC4 & AC6: builds a CR-009 multi-step DAG routine, previews parallel waves, inspects partial-failure step timeline, and opens Morning Briefing drawer', async () => {
    const user = userEvent.setup();

    const routines: Array<Record<string, unknown>> = [
      {
        id: 'rtn_dag_1',
        bot_id: 'bot_atlas',
        name: 'My Morning Routine',
        instruction: 'Run 12-step executive morning routine.',
        enabled: true,
        version: 2,
        workflow_mode: 'dag',
        briefing_template: 'morning-executive-v1',
        triggers: [{ kind: 'schedule', spec: { cron: '0 8 * * 1-5', tz: 'America/New_York' } }],
        steps: [
          { step_key: 'calendar', title: 'Check calendar', depends_on: [], on_failure: 'continue' },
          { step_key: 'slack', title: 'Scan Slack', depends_on: [], on_failure: 'continue' },
          { step_key: 'compile', title: 'Compile briefing', depends_on: ['calendar', 'slack'], on_failure: 'abort' },
        ],
      },
    ];

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines' && method === 'GET') {
        return jsonResponse({ items: routines });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        const created = { id: 'rtn_dag_2', bot_id: 'bot_atlas', version: 1, ...body };
        routines.push(created);
        return jsonResponse(created, 200);
      }
      if (url.pathname === '/api/v1/routines/rtn_dag_1') {
        return jsonResponse(routines[0]);
      }
      if (url.pathname === '/api/v1/routines/rtn_dag_1/runs') {
        return jsonResponse({
          items: [
            {
              id: 'run_dag_1',
              routine_id: 'rtn_dag_1',
              fire_id: 'fire_dag_001',
              status: 'done',
              scheduled_at: '2026-12-14T08:00:00Z',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/routines/rtn_dag_1/runs/fire_dag_001/steps') {
        return jsonResponse({
          routine_id: 'rtn_dag_1',
          fire_id: 'fire_dag_001',
          workflow_mode: 'dag',
          briefing_template: 'morning-executive-v1',
          briefing_url: '/api/v1/artifacts/briefing-001.md',
          items: [
            {
              id: 'sr_1',
              routine_run_id: 'run_dag_1',
              step_id: 'st_1',
              step_key: 'calendar',
              title: 'Check calendar',
              status: 'done',
              attempt: 1,
              output_summary: '4 meetings today; no conflicts.',
            },
            {
              id: 'sr_2',
              routine_run_id: 'run_dag_1',
              step_id: 'st_2',
              step_key: 'slack',
              title: 'Scan Slack',
              status: 'failed',
              attempt: 2,
              error_code: 'connector_timeout',
            },
            {
              id: 'sr_3',
              routine_run_id: 'run_dag_1',
              step_id: 'st_3',
              step_key: 'compile',
              title: 'Compile briefing',
              status: 'done',
              attempt: 1,
              output_summary: 'Consolidated briefing published with partial failure note.',
            },
          ],
        });
      }
      if (url.pathname.endsWith('/webhook')) {
        return jsonResponse({ id: 'whk_dag', routine_id: 'rtn_dag_1' });
      }
      return jsonResponse({}, 404);
    });

    renderRoutines(fetchMock as unknown as typeof fetch);

    // Per-step DAG timeline renders partial-failure statuses clearly
    expect(await screen.findByTestId('routine-dag-run-timeline')).toBeInTheDocument();
    expect(await screen.findByTestId('routine-dag-step-node-calendar')).toHaveTextContent('Done');
    expect(screen.getByTestId('routine-dag-step-node-slack')).toHaveTextContent('Failed');
    expect(screen.getByText(/Partial failure: 2 done, 1 failed/)).toBeInTheDocument();

    // Open Consolidated Morning Briefing drawer
    await user.click(screen.getByTestId('routine-briefing-open'));
    expect(await screen.findByTestId('routine-briefing-drawer')).toBeInTheDocument();
    expect(screen.getByTestId('routine-briefing-url')).toHaveTextContent(
      '/api/v1/artifacts/briefing-001.md',
    );
    await user.click(within(screen.getByTestId('routine-briefing-drawer')).getByText('Close'));

    // Build a new DAG routine: mode toggle, add step, preview parallel waves, save
    await user.click(screen.getByTestId('routine-new'));
    await user.click(screen.getByTestId('routine-workflow-mode-dag'));
    expect(screen.getByTestId('routine-dag-builder')).toBeInTheDocument();
    await user.click(screen.getByTestId('routine-step-add'));
    await user.click(screen.getByTestId('routine-dag-preview'));
    expect(screen.getByTestId('routine-dag-waves')).toHaveTextContent('Wave 1');
    expect(screen.getByTestId('routine-dag-waves')).toHaveTextContent('Wave 2');

    // Toggle a dependency checkbox
    const depCheckboxes = screen.getAllByTestId('routine-step-depends');
    expect(depCheckboxes.length).toBeGreaterThan(0);
    await user.click(depCheckboxes[0]!);
    // Toggle back to ensure no cycle before save
    await user.click(depCheckboxes[0]!);

    await user.type(screen.getByTestId('routine-name-input'), 'Ops DAG');
    await user.click(screen.getByTestId('routine-save'));
    expect(await within(screen.getByTestId('routines-list')).findByText('Ops DAG')).toBeInTheDocument();
  });
});
