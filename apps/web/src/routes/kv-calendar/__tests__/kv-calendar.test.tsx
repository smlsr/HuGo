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
  type PermissionCheck,
} from '../../../app';
import {
  KvCalendarScreen,
  RoutinesOutputBridge,
  RunTransferAttachmentsScreen,
} from '../index';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderWithProviders(
  ui: React.ReactNode,
  opts: { fetchImpl: typeof fetch; permissions: readonly PermissionCheck[] },
) {
  const bundle = createHugoApiClient({ fetch: opts.fetchImpl });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: { id: 'usr_owner', email: 'owner@acme.test', name: 'Owner', accountId: 'acct_acme' },
      permissions: new Set(opts.permissions.map((p) => `${p.obj}:${p.act}`)),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>{ui}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CAP-COLLAB-UI-03 KV, Calendar (S50), Run Transfer, Attachments & Routine Output (S51, S11)', () => {
  it('AC1 & AC2: Given stale KV edit returning 409, conflict & reload button render; Calendar renders bot timezone (America/New_York) with timezone label and event actions', async () => {
    const user = userEvent.setup();
    let currentVersion = 2;

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/atlas/kv' && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              namespace: 'bot',
              key: 'report.last_sent',
              value: '2026-12-01',
              value_type: 'string',
              version: 1,
              pinned: false,
              tainted: true,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/kv/report.last_sent' && input.method === 'PUT') {
        const body = (await input.json()) as { expected_version?: number; value: unknown };
        if (body.expected_version && body.expected_version < currentVersion) {
          return jsonResponse({ detail: 'Stale version 1; latest is 2', status: 409 }, 409);
        }
        currentVersion += 1;
        return jsonResponse({
          namespace: 'bot',
          key: 'report.last_sent',
          value: body.value,
          value_type: 'string',
          version: currentVersion,
          pinned: true,
          tainted: false,
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/kv/report.last_sent' && input.method === 'GET') {
        return jsonResponse({
          namespace: 'bot',
          key: 'report.last_sent',
          value: '2026-12-10-server',
          value_type: 'string',
          version: 2,
          pinned: false,
          tainted: false,
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/kv/report.last_sent' && input.method === 'DELETE') {
        return new Response(null, { status: 204 });
      }
      if (url.pathname === '/api/v1/kv' && input.method === 'GET') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/calendar/now') {
        return jsonResponse({
          now: '2026-12-12T22:00:00Z',
          timezone: 'America/New_York',
          timezone_source: 'bot',
          utc_offset: '-05:00',
          local_date: '2026-12-12',
          local_time: '17:00',
          day_of_week: 'Saturday',
        });
      }
      if (url.pathname === '/api/v1/calendar/events' && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: 'ev_1',
              kind: 'reminder',
              title: 'Send weekly metrics',
              starts_at: '2026-12-13T15:00:00Z',
              timezone: 'America/New_York',
              status: 'scheduled',
              version: 1,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/calendar/events' && input.method === 'POST') {
        return jsonResponse(
          {
            id: 'ev_2',
            kind: 'reminder',
            title: 'Board review',
            starts_at: '2026-12-13T18:00:00Z',
            timezone: 'America/New_York',
            status: 'scheduled',
            version: 1,
          },
          201,
        );
      }
      if (url.pathname === '/api/v1/calendar/events/ev_1' && input.method === 'PATCH') {
        return jsonResponse({
          id: 'ev_1',
          kind: 'reminder',
          title: 'Send weekly metrics',
          starts_at: '2026-12-13T15:00:00Z',
          timezone: 'America/New_York',
          status: 'scheduled',
          version: 2,
        });
      }
      if (url.pathname === '/api/v1/calendar/events/ev_1/cancel' && input.method === 'POST') {
        return jsonResponse({
          id: 'ev_1',
          kind: 'reminder',
          title: 'Send weekly metrics',
          starts_at: '2026-12-13T15:00:00Z',
          timezone: 'America/New_York',
          status: 'cancelled',
        });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<KvCalendarScreen botId="atlas" />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'kv', act: 'read' },
        { obj: 'kv', act: 'write' },
        { obj: 'kv', act: 'admin' },
        { obj: 'calendar', act: 'read' },
        { obj: 'calendar', act: 'write' },
      ],
    });

    // AC2: Bot timezone and timezone label shown in header and event row
    expect(await screen.findByTestId('calendar-timezone-pill')).toHaveTextContent('America/New_York');
    expect(await screen.findByTestId('calendar-event-row')).toHaveTextContent('America/New_York');

    // AC1: Edit KV entry with stale version -> 409 conflict alert with current server value and reload button
    await user.click(await screen.findByTestId('kv-row'));
    await user.click(screen.getByTestId('kv-edit-save'));
    const conflictAlert = await screen.findByTestId('kv-conflict-alert');
    expect(conflictAlert).toHaveTextContent('Stale version 1');
    expect(conflictAlert).toHaveTextContent('2026-12-10-server');

    await user.click(screen.getByTestId('kv-conflict-reload'));
    expect(screen.queryByTestId('kv-conflict-alert')).not.toBeInTheDocument();

    // Tainted confirmation, pin toggle, delete confirm, namespace switch
    await user.click(screen.getByTestId('kv-confirm-tainted'));
    await user.click(screen.getByTestId('kv-pin-toggle'));
    await user.click(screen.getByTestId('kv-delete'));
    await user.click(await screen.findByTestId('kv-delete-confirm'));

    const nsTabs = screen.getAllByTestId('kv-namespace-tab');
    await user.click(nsTabs[2]!); // account

    // Calendar range, create event, edit, cancel
    await user.click(screen.getByRole('button', { name: 'month' }));
    await user.click(screen.getByTestId('calendar-event-new'));
    await user.type(screen.getByLabelText('Event title'), 'Board review');
    await user.click(screen.getByTestId('calendar-event-submit'));

    await user.click(await screen.findByTestId('calendar-event-row'));
    await user.click(screen.getByTestId('calendar-event-save'));
    await user.click(screen.getByTestId('calendar-event-cancel'));
    await user.click(await screen.findByTestId('calendar-cancel-confirm'));
  });

  it('AC3 & AC4: Given an active run on S51, transfer completes showing Completed status; routine output renders summary, sentinel, and downloadable attachments', async () => {
    const user = userEvent.setup();
    let transferCreated = false;

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/runs/run_01/transfers' && input.method === 'GET') {
        return jsonResponse({
          items: transferCreated
            ? [
                {
                  id: 'tr_1',
                  run_id: 'run_01',
                  source_device_id: 'host',
                  target_device_id: 'dev_macbook',
                  mode: 'checkpoint',
                  status: 'resumed',
                  from_fence: 4,
                  to_fence: 5,
                  prompt_pack_sha: 'packsha1234567890',
                },
              ]
            : [],
        });
      }
      if (url.pathname === '/api/v1/runs/run_01/transfers' && input.method === 'POST') {
        transferCreated = true;
        return jsonResponse(
          {
            id: 'tr_1',
            run_id: 'run_01',
            source_device_id: 'host',
            target_device_id: 'dev_macbook',
            mode: 'checkpoint',
            status: 'resumed',
            from_fence: 4,
            to_fence: 5,
            prompt_pack_sha: 'packsha1234567890',
          },
          202,
        );
      }
      if (url.pathname === '/api/v1/bots/atlas/transfers' && input.method === 'POST') {
        return jsonResponse({ batch_id: 'batch_1', items: [] }, 202);
      }
      if (url.pathname === '/api/v1/runs/run_01/task-name' && input.method === 'PUT') {
        return jsonResponse({
          bot_id: 'atlas',
          task_slug: 'weekly-report',
          task_name: 'Weekly Report',
          address: '@atlas/weekly-report',
          kind: 'run',
        });
      }
      if (url.pathname === '/api/v1/runs/run_01/attachments' && input.method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: 'att_in_1',
              sha256: 'a'.repeat(64),
              filename: 'input.csv',
              mime_type: 'text/csv',
              size_bytes: 512,
              direction: 'input',
              role: 'input',
              source: 'user',
              tainted: false,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/runs/run_01/attachments' && input.method === 'POST') {
        return jsonResponse(
          {
            id: 'att_in_2',
            sha256: 'a'.repeat(64),
            filename: 'report.csv',
            mime_type: 'text/plain',
            size_bytes: 256,
            direction: 'input',
            role: 'input',
            source: 'user',
            tainted: false,
          },
          201,
        );
      }
      if (url.pathname.endsWith('/content') && input.method === 'GET') {
        return new Response('csv-data', { status: 200 });
      }
      if (url.pathname === '/api/v1/attachments/att_in_1' && input.method === 'DELETE') {
        return new Response(null, { status: 204 });
      }
      if (url.pathname === '/api/v1/routines/rt_01/runs/fire_01/output' && input.method === 'GET') {
        return jsonResponse({
          routine_id: 'rt_01',
          fire_id: 'fire_01',
          sentinel: 'none',
          summary: 'Generated daily KPI summary cleanly.',
          delivered_to: [{ kind: 'board', id: 'ops-board' }],
          attachments: [
            {
              id: 'att_out_1',
              sha256: 'c'.repeat(64),
              filename: 'kpi.pdf',
              mime_type: 'application/pdf',
              size_bytes: 2048,
              direction: 'output',
              role: 'report',
              source: 'routine_output',
              tainted: false,
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/routines/rt_01/attachments' && input.method === 'PUT') {
        return jsonResponse({
          items: [
            {
              id: 'att_st_1',
              sha256: 'b'.repeat(64),
              filename: 'standing-input.pdf',
              mime_type: 'application/pdf',
              size_bytes: 1024,
              direction: 'input',
              role: 'input',
              source: 'routine_context',
              standing: true,
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = renderWithProviders(
      <RunTransferAttachmentsScreen runId="run_01" botId="atlas" />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'run', act: 'read' },
          { obj: 'run', act: 'write' },
          { obj: 'run', act: 'transfer' },
          { obj: 'attachment', act: 'read' },
          { obj: 'attachment', act: 'write' },
        ],
      },
    );

    // AC3: Open transfer modal, confirm, verify "Completed" status
    await user.click(await screen.findByTestId('run-transfer-open'));
    await user.click(await screen.findByTestId('run-transfer-confirm'));
    expect(await screen.findByTestId('run-transfer-state')).toHaveTextContent('Completed');

    // Transfer all + task name
    await user.click(screen.getByTestId('bot-transfer-all'));
    await user.type(screen.getByLabelText('Task name'), 'Weekly Report');
    await user.click(screen.getByTestId('run-task-name'));

    // Attachments add, download, delete
    await user.click(screen.getByTestId('run-attachment-add'));
    const downloadBtns = await screen.findAllByTestId('run-attachment-open');
    await user.click(downloadBtns[0]!);
    await user.click(screen.getByTestId('run-attachment-delete'));
    await user.click(await screen.findByTestId('run-attachment-delete-confirm'));

    // AC4: Open routine output -> summary, sentinel, downloadable attachment, standing save
    await user.click(screen.getByTestId('routine-output-open'));
    const outDetail = await screen.findByTestId('routine-output-detail');
    expect(outDetail).toHaveTextContent('Generated daily KPI summary cleanly.');
    expect(outDetail).toHaveTextContent('Normal output');
    expect(outDetail).toHaveTextContent('kpi.pdf');
    await user.click(screen.getByRole('button', { name: 'Download kpi.pdf' }));
    await user.click(screen.getByTestId('routine-attachments-save'));
    unmount();

    // S11 RoutinesOutputBridge clickable
    const opened: Array<[string, string]> = [];
    renderWithProviders(
      <RoutinesOutputBridge onOpenRoutineOutput={(r, f) => opened.push([r, f])} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [{ obj: 'routine', act: 'read' }],
      },
    );
    await user.click(await screen.findByTestId('routine-run-output'));
    expect(opened).toEqual([['rt_01', 'fire_01']]);
  });

  it('hides transfer controls without run:transfer permission and handles offline state', async () => {
    const fetchMock = vi.fn(async () => jsonResponse({ items: [] }));
    const { unmount } = renderWithProviders(
      <RunTransferAttachmentsScreen runId="run_02" />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'run', act: 'read' },
          { obj: 'attachment', act: 'read' },
        ],
      },
    );
    await screen.findByTestId('screen-run-transfer');
    expect(screen.queryByTestId('run-transfer-open')).not.toBeInTheDocument();
    expect(screen.queryByTestId('bot-transfer-all')).not.toBeInTheDocument();
    expect(screen.queryByTestId('run-attachment-add')).not.toBeInTheDocument();
    unmount();

    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    renderWithProviders(<KvCalendarScreen botId="atlas" />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'kv', act: 'read' },
        { obj: 'calendar', act: 'read' },
      ],
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });
});
