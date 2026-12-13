// Tests for WEB-ROUTINES (S11: Routines)
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import {
  RoutinesRoute,
  computeNextThreeFireTimes,
  serializeDraftTriggers,
} from './route';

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
    await user.click(await screen.findByTestId('webhook-rotate'));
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

  it('Bugbot R1 #15-#22: custom cron serialization, strict webhook secret, accurate next fires, DAG step rename/delete & empty validation, read gate, offline retry, and Run now selection', async () => {
    const user = userEvent.setup();

    // #15: serializeDraftTriggers omits preset for custom cron and omits cron for named presets
    expect(
      serializeDraftTriggers([
        {
          localId: '1',
          kind: 'schedule',
          preset: 'custom',
          cron: '30 14 * * 1-5',
          hour: 9,
          minute: 0,
          tz: 'America/New_York',
          header: '',
          source: '',
        },
        {
          localId: '2',
          kind: 'schedule',
          preset: 'weekdays',
          cron: '0 9 * * 1-5',
          hour: 9,
          minute: 0,
          tz: 'America/New_York',
          header: '',
          source: '',
        },
      ]),
    ).toEqual([
      { kind: 'schedule', spec: { cron: '30 14 * * 1-5', tz: 'America/New_York' } },
      { kind: 'schedule', spec: { preset: 'weekdays', hour: 9, minute: 0, tz: 'America/New_York' } },
    ]);

    // #17: computeNextThreeFireTimes covers non-schedule, once, hourly cron, and DST transitions
    expect(
      computeNextThreeFireTimes({ triggers: [{ kind: 'webhook', spec: {} }] }),
    ).toEqual([]);
    expect(
      computeNextThreeFireTimes(
        { triggers: [{ kind: 'once', spec: { at: '2026-12-20T15:00:00Z', tz: 'UTC' } }] },
        new Date('2026-12-14T00:00:00Z'),
      ),
    ).toEqual(['2026-12-20T15:00:00Z (UTC)']);
    expect(
      computeNextThreeFireTimes(
        { triggers: [{ kind: 'once', spec: { at: '2026-12-10T15:00:00Z', tz: 'UTC' } }] },
        new Date('2026-12-14T00:00:00Z'),
      ),
    ).toEqual([]);
    expect(
      computeNextThreeFireTimes(
        { triggers: [{ kind: 'schedule', spec: { cron: '0 * * * *', tz: 'UTC' } }] },
        new Date('2026-12-14T07:00:00Z'),
      ),
    ).toEqual([
      '2026-12-14T08:00:00Z (UTC)',
      '2026-12-14T09:00:00Z (UTC)',
      '2026-12-14T10:00:00Z (UTC)',
    ]);
    // DST spring-forward in America/New_York (2026-03-08): Fri Mar 6 is EST (UTC-5 -> 14:00Z), Mon Mar 9 is EDT (UTC-4 -> 13:00Z)
    expect(
      computeNextThreeFireTimes(
        { triggers: [{ kind: 'schedule', spec: { cron: '0 9 * * 1-5', tz: 'America/New_York' } }] },
        new Date('2026-03-06T12:00:00Z'),
      ),
    ).toEqual([
      '2026-03-06T14:00:00Z (America/New_York)',
      '2026-03-09T13:00:00Z (America/New_York)',
      '2026-03-10T13:00:00Z (America/New_York)',
    ]);
    // Opus parity: weekly runs on Sunday (hour/minute default to 0), invalid tz returns [], @daily works
    expect(
      computeNextThreeFireTimes(
        { triggers: [{ kind: 'schedule', spec: { preset: 'weekly', tz: 'UTC' } }] },
        new Date('2026-12-12T10:00:00Z'), // Saturday
      ),
    ).toEqual([
      '2026-12-13T00:00:00Z (UTC)',
      '2026-12-20T00:00:00Z (UTC)',
      '2026-12-27T00:00:00Z (UTC)',
    ]);
    expect(
      computeNextThreeFireTimes(
        { triggers: [{ kind: 'schedule', spec: { cron: '0 9 * * *', tz: 'Invalid/Zone' } }] },
        new Date('2026-12-12T10:00:00Z'),
      ),
    ).toEqual([]);

    // #20: Missing routine:read renders shell-forbidden and makes zero API calls
    const forbiddenFetch = vi.fn(async () => jsonResponse({}, 500));
    renderRoutines(forbiddenFetch as unknown as typeof fetch, [{ obj: 'bot', act: 'read' }]);
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(forbiddenFetch).not.toHaveBeenCalled();
    cleanup();

    // #21: Offline state renders explicit Retry button that refetches
    let offlineAttempts = 0;
    const offlineFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines') {
        offlineAttempts += 1;
        return jsonResponse({ code: 'bot_offline', detail: 'Bot device is offline.' }, 503);
      }
      return jsonResponse({}, 404);
    });
    renderRoutines(offlineFetch as unknown as typeof fetch);
    const offlineRetry = await screen.findByTestId('routines-offline-retry');
    await user.click(offlineRetry);
    await waitFor(() => expect(offlineAttempts).toBeGreaterThanOrEqual(2));
    cleanup();

    // #15, #16, #18, #19, #22 interactive checks
    const createdPayloads: Array<Record<string, unknown>> = [];
    const runsByRoutine: Record<string, Array<Record<string, unknown>>> = {
      rtn_1: [],
      rtn_2: [],
    };
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines' && method === 'GET') {
        return jsonResponse({
          items: [
            { id: 'rtn_1', bot_id: 'bot_atlas', name: 'first-routine', enabled: true, triggers: [{ kind: 'webhook', spec: {} }] },
            { id: 'rtn_2', bot_id: 'bot_atlas', name: 'second-routine', enabled: true, triggers: [{ kind: 'schedule', spec: { cron: '0 * * * *', tz: 'UTC' } }] },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines' && method === 'POST') {
        const body = (await req.json()) as Record<string, unknown>;
        createdPayloads.push(body);
        return jsonResponse({ id: 'rtn_created', bot_id: 'bot_atlas', ...body });
      }
      if (url.pathname === '/api/v1/routines/rtn_1') {
        return jsonResponse({ id: 'rtn_1', bot_id: 'bot_atlas', name: 'first-routine', enabled: true, triggers: [{ kind: 'webhook', spec: {} }] });
      }
      if (url.pathname === '/api/v1/routines/rtn_2') {
        return jsonResponse({ id: 'rtn_2', bot_id: 'bot_atlas', name: 'second-routine', enabled: true, triggers: [{ kind: 'schedule', spec: { cron: '0 * * * *', tz: 'UTC' } }] });
      }
      if (url.pathname.match(/^\/api\/v1\/routines\/(rtn_1|rtn_2)\/runs$/) && method === 'GET') {
        const id = url.pathname.split('/')[4]!;
        return jsonResponse({ items: runsByRoutine[id] ?? [] });
      }
      if (url.pathname === '/api/v1/routines/rtn_2/run' && method === 'POST') {
        const run = { id: 'run_second', routine_id: 'rtn_2', fire_id: 'fire_second_001', status: 'dispatched' };
        runsByRoutine.rtn_2 = [run];
        return jsonResponse(run);
      }
      if (url.pathname === '/api/v1/routines/rtn_1/webhook' && method === 'GET') {
        return jsonResponse({ id: 'whk_1', url: '/api/v1/hooks/whk_1' });
      }
      if (url.pathname === '/api/v1/routines/rtn_2/webhook' && method === 'GET') {
        // #16: Backend RTN-WEBHOOK planned route returns 501
        return new Response(null, { status: 501 });
      }
      if (url.pathname.endsWith('/webhook:rotate') && method === 'POST') {
        // #16: omit secret from server response
        return jsonResponse({ id: 'whk_1', url: '/api/v1/hooks/whk_1' });
      }
      return jsonResponse({}, 404);
    });

    renderRoutines(fetchMock as unknown as typeof fetch);
    expect(
      await within(await screen.findByTestId('routines-list')).findByText('first-routine'),
    ).toBeInTheDocument();
    // Webhook-only routine shows fallback text instead of fabricated fires
    expect(screen.getByText(/No scheduled fires/)).toBeInTheDocument();

    // #16: Missing server secret shows explicit error and does NOT render fabricated whsec_
    await user.click(await screen.findByTestId('webhook-rotate'));
    expect(await screen.findByTestId('routines-action-error')).toHaveTextContent(
      /Webhook rotation not available yet/i,
    );
    expect(screen.queryByTestId('webhook-secret-once')).not.toBeInTheDocument();

    // #22 & #16 (501): Clicking Run now on non-selected second routine switches detail & runs card to rtn_2,
    // and 501 on GET /webhook displays "Webhook rotation not available yet." and hides rotate button.
    await user.click(screen.getByTestId('routine-run-now-rtn_2'));
    expect(
      await within(await screen.findByTestId('routine-runs-list')).findByText(/fire_second_001/),
    ).toBeInTheDocument();
    expect(await screen.findByTestId('routine-webhook-panel')).toHaveTextContent(
      'Webhook rotation not available yet.',
    );
    expect(screen.queryByTestId('webhook-rotate')).not.toBeInTheDocument();

    // #15, #18, #19, R2 #3: Custom cron + DAG step rename (clear -> transient collision -> final key) preserves downstream depends_on
    await user.click(screen.getByTestId('routine-new'));
    const cronInput = screen.getByLabelText('Trigger 1 cron');
    await user.clear(cronInput);
    await user.type(cronInput, '15 6 * * *');
    expect(screen.getByLabelText('Trigger 1 preset')).toHaveValue('custom');

    await user.click(screen.getByTestId('routine-workflow-mode-dag'));
    const step1Key = screen.getByLabelText('Step 1 key');
    // Backspace to empty, transiently collide with "inbox", then rename to "cal_fetch"
    await user.clear(step1Key);
    await user.type(step1Key, 'inbox');
    await user.clear(step1Key);
    await user.type(step1Key, 'cal_fetch');
    expect(screen.queryByTestId('routine-dag-cycle-error')).not.toBeInTheDocument();
    // Both cal_fetch and inbox must remain checked on compile step
    const compileCheckboxes = screen
      .getAllByTestId('routine-step-depends')
      .filter((el) => el.getAttribute('data-step-key') === 'compile') as HTMLInputElement[];
    expect(compileCheckboxes).toHaveLength(2);
    expect(compileCheckboxes.every((cb) => cb.checked)).toBe(true);
    expect(compileCheckboxes.map((cb) => cb.getAttribute('data-dep-key'))).toEqual([
      'cal_fetch',
      'inbox',
    ]);

    // Remove all 3 steps -> empty DAG error & disabled routine-save
    const removeButtons = () => screen.getAllByText('Remove step');
    await user.click(removeButtons()[0]!);
    expect(screen.queryByTestId('routine-dag-cycle-error')).not.toBeInTheDocument();
    await user.click(removeButtons()[0]!);
    await user.click(removeButtons()[0]!);
    expect(screen.getByTestId('routine-dag-cycle-error')).toHaveTextContent(
      /Add at least one DAG step/,
    );
    expect(screen.getByTestId('routine-save')).toBeDisabled();

    // Re-add one step and save -> custom cron serialized without preset
    await user.click(screen.getByTestId('routine-step-add'));
    await user.type(screen.getByTestId('routine-name-input'), 'Custom Cron DAG');
    await user.click(screen.getByTestId('routine-save'));
    await waitFor(() => expect(createdPayloads).toHaveLength(1));
    expect(createdPayloads[0]!.triggers).toEqual([
      { kind: 'schedule', spec: { cron: '15 6 * * *', tz: 'America/New_York' } },
    ]);
  });

  it('Bugbot R2 #4-#7: cron DOW 5-7/7-5, CRON_TZ serialization, DST fall-back & naive once TZ, and webhook pending gate', async () => {
    // R2 #4: DOW 5-7 includes Sunday (0); 7-5 is rejected
    const friSatSun = computeNextThreeFireTimes(
      {
        id: 'r_dow',
        triggers: [{ kind: 'schedule', spec: { cron: '0 9 * * 5-7', tz: 'UTC' } }],
      },
      new Date('2026-12-11T08:00:00Z'), // Friday 08:00Z
    );
    expect(friSatSun).toEqual([
      '2026-12-11T09:00:00Z (UTC)', // Fri
      '2026-12-12T09:00:00Z (UTC)', // Sat
      '2026-12-13T09:00:00Z (UTC)', // Sun (7 -> 0)
    ]);
    const reversedDow = computeNextThreeFireTimes(
      {
        id: 'r_dow_bad',
        triggers: [{ kind: 'schedule', spec: { cron: '0 9 * * 7-5', tz: 'UTC' } }],
      },
      new Date('2026-12-11T08:00:00Z'),
    );
    expect(reversedDow).toEqual([]);

    // R2 #5: serializeDraftTriggers preserves CRON_TZ when tz field is blank
    const serialized = serializeDraftTriggers([
      {
        localId: 't_cron_tz',
        kind: 'schedule',
        preset: 'custom',
        cron: 'CRON_TZ=America/New_York 30 8 * * 1-5',
        hour: 8,
        minute: 30,
        tz: '',
        header: 'X-Hugo-Signature',
        source: 'webhook',
      },
    ]);
    expect(serialized).toEqual([
      {
        kind: 'schedule',
        spec: {
          cron: 'CRON_TZ=America/New_York 30 8 * * 1-5',
          tz: 'America/New_York',
        },
      },
    ]);

    // R2 #6a: Autumn DST fall-back (America/New_York 2026-11-01 01:30 repeats at 05:30Z EDT and 06:30Z EST)
    // Must fire ONCE on Nov 1 at 05:30Z and skip the repeated 06:30Z EST occurrence
    const dstFallBack = computeNextThreeFireTimes(
      {
        id: 'r_dst',
        triggers: [{ kind: 'schedule', spec: { cron: '30 1 * * *', tz: 'America/New_York' } }],
      },
      new Date('2026-11-01T04:55:00Z'),
    );
    expect(dstFallBack).toEqual([
      '2026-11-01T05:30:00Z (America/New_York)',
      '2026-11-02T06:30:00Z (America/New_York)',
      '2026-11-03T06:30:00Z (America/New_York)',
    ]);

    // R2 #6b: Timezone-naive `once` timestamp interpreted in resolvedTz (America/New_York UTC-5 in Dec)
    const naiveOnce = computeNextThreeFireTimes(
      {
        id: 'r_once_naive',
        triggers: [{ kind: 'once', spec: { at: '2026-12-20T09:00', tz: 'America/New_York' } }],
      },
      new Date('2026-12-12T00:00:00Z'),
    );
    expect(naiveOnce).toEqual(['2026-12-20T14:00:00Z (America/New_York)']);

    // R2 #7: Hide webhook-rotate while GET /webhook is still pending
    let resolveWebhook!: (res: Response) => void;
    const pendingWebhook = new Promise<Response>((resolve) => {
      resolveWebhook = resolve;
    });
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas', status: 'online' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines') {
        return jsonResponse({
          items: [{ id: 'rtn_slow_wh', bot_id: 'bot_atlas', name: 'slow-wh', enabled: true, triggers: [] }],
        });
      }
      if (url.pathname === '/api/v1/routines/rtn_slow_wh') {
        return jsonResponse({ id: 'rtn_slow_wh', bot_id: 'bot_atlas', name: 'slow-wh', enabled: true, triggers: [] });
      }
      if (url.pathname === '/api/v1/routines/rtn_slow_wh/runs') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/routines/rtn_slow_wh/webhook') {
        return pendingWebhook;
      }
      return jsonResponse({}, 404);
    });

    renderRoutines(fetchMock as unknown as typeof fetch);
    const panel = await screen.findByTestId('routine-webhook-panel');
    expect(panel).toHaveAttribute('data-webhook-state', 'loading');
    expect(screen.queryByTestId('webhook-rotate')).not.toBeInTheDocument();

    resolveWebhook(new Response(null, { status: 501 }));
    await waitFor(() => {
      expect(screen.getByTestId('routine-webhook-panel')).toHaveAttribute(
        'data-webhook-state',
        'unimplemented',
      );
    });
    expect(screen.queryByTestId('webhook-rotate')).not.toBeInTheDocument();
  });

  it('AC3 (CR-032): Pause, Run now, and Delete action buttons have generous symmetric horizontal padding and nowrap, and clicking routine titles selects the routine', async () => {
    const user = userEvent.setup();
    const routineId = '01J0SEED000000000000RTN001';
    const secondRoutineId = '01J0SEED000000000000RTN002';
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'Atlas', status: 'online' }] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/routines') {
        return jsonResponse({
          items: [
            {
              id: routineId,
              bot_id: 'bot_atlas',
              name: 'Daily Digest',
              enabled: true,
              triggers: [],
            },
            {
              id: secondRoutineId,
              bot_id: 'bot_atlas',
              name: 'Weekly Rollup',
              enabled: true,
              triggers: [],
            },
          ],
        });
      }
      if (url.pathname === `/api/v1/routines/${routineId}`) {
        return jsonResponse({
          id: routineId,
          bot_id: 'bot_atlas',
          name: 'Daily Digest',
          enabled: true,
          triggers: [],
        });
      }
      if (url.pathname === `/api/v1/routines/${secondRoutineId}`) {
        return jsonResponse({
          id: secondRoutineId,
          bot_id: 'bot_atlas',
          name: 'Weekly Rollup',
          enabled: true,
          triggers: [],
        });
      }
      if (
        url.pathname === `/api/v1/routines/${routineId}/runs` ||
        url.pathname === `/api/v1/routines/${secondRoutineId}/runs`
      ) {
        return jsonResponse({ items: [] });
      }
      if (
        url.pathname === `/api/v1/routines/${routineId}/webhook` ||
        url.pathname === `/api/v1/routines/${secondRoutineId}/webhook`
      ) {
        return new Response(null, { status: 501 });
      }
      return jsonResponse({}, 404);
    });

    renderRoutines(fetchMock as unknown as typeof fetch);

    const pauseBtn = await screen.findByTestId('routine-pause');
    const runNowBtn = screen.getByTestId('routine-run-now');
    const deleteBtn = screen.getByTestId(`routine-delete-${routineId}`);

    for (const btn of [pauseBtn, runNowBtn, deleteBtn]) {
      expect(btn.style.paddingLeft).toBe('var(--hugo-control-padding-x-sm, 14px)');
      expect(btn.style.paddingRight).toBe('var(--hugo-control-padding-x-sm, 14px)');
      expect(btn.style.whiteSpace).toBe('nowrap');
      expect(btn.style.boxSizing).toBe('border-box');
    }

    // Clicking a routine title in the list selects that routine and updates the detail EntityLabel
    await user.click(screen.getByText('Weekly Rollup'));
    const detailLabel = await waitFor(() => {
      const el = document.querySelector(`[data-entity-id="${secondRoutineId}"]`) as HTMLElement | null;
      expect(el).toBeInTheDocument();
      return el as HTMLElement;
    });
    expect(detailLabel).toHaveTextContent('Weekly Rollup');
    expect(detailLabel).not.toHaveTextContent(secondRoutineId);

    await user.click(detailLabel);
    expect(detailLabel).toHaveAttribute('data-id-pinned', 'true');
    expect(detailLabel).toHaveTextContent(secondRoutineId);

    await user.keyboard('{Escape}');
    expect(detailLabel).toHaveAttribute('data-id-pinned', 'false');
    expect(detailLabel).toHaveTextContent('Weekly Rollup');
  });
});
