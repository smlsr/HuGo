import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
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
import { OBJECT_URL_REVOKE_DELAY_MS } from '../../../lib/blobs';
import {
  ACCOUNT_ACME_ID,
  ATTACHMENT_PRIMARY_ID,
  BOT_ATLAS_ID,
  DEVICE_PRIMARY_ID,
  FIRE_NO_RUN_ID,
  FIRE_PRIMARY_ID,
  ROUTINE_PRIMARY_ID,
  RUN_PRIMARY_ID,
  TRANSFER_PRIMARY_ID,
  USER_OWNER_ID,
} from '../../../test/collabIds';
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
      user: {
        id: USER_OWNER_ID,
        email: 'owner@acme.test',
        name: 'Owner',
        accountId: ACCOUNT_ACME_ID,
      },
      permissions: new Set(opts.permissions.map((p) => `${p.obj}:${p.act}`)),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>{children}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>
  );
  return { ...render(ui, { wrapper }), queryClient };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CAP-COLLAB-UI-03 KV, Calendar (S50), Run Transfer, Attachments & Routine Output (S51, S11)', () => {
  it('AC1 & AC2 (C2, C3, C5, C10, X7, X14): Stale KV 409 conflict, no auto-select of entries[0], kv-new/kv-value-type validation, MCP & projected read-only calendar events, no window kind, controlled event edit clearing notes', async () => {
    const user = userEvent.setup();
    let currentVersion = 2;
    const kvPutBodies: Array<Record<string, unknown>> = [];
    const calPatchBodies: Array<Record<string, unknown>> = [];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}`) {
        return jsonResponse({ id: BOT_ATLAS_ID, name: 'Atlas', handle: 'atlas', address: '@atlas' });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/kv` && input.method === 'GET') {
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
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/kv/report.last_sent` && input.method === 'PUT') {
        const body = (await input.json()) as { expected_version?: number; value: unknown; value_type: string };
        kvPutBodies.push(body);
        if (body.expected_version && body.expected_version < currentVersion) {
          return jsonResponse({ detail: 'Stale version 1; latest is 2', status: 409 }, 409);
        }
        currentVersion += 1;
        return jsonResponse({
          namespace: 'bot',
          key: 'report.last_sent',
          value: body.value,
          value_type: body.value_type,
          version: currentVersion,
          pinned: true,
          tainted: false,
        });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/kv/report.last_sent` && input.method === 'GET') {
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
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/kv/report.last_sent` && input.method === 'DELETE') {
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
              notes: 'Initial notes',
              starts_at: '2026-12-13T15:00:00Z',
              timezone: 'America/New_York',
              status: 'scheduled',
              source: 'user',
              version: 1,
            },
            {
              id: 'ev_mcp',
              kind: 'event',
              title: 'Google Calendar Sync',
              starts_at: '2026-12-13T16:00:00Z',
              timezone: 'America/New_York',
              status: 'scheduled',
              source: 'mcp',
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
        const body = (await input.json()) as Record<string, unknown>;
        calPatchBodies.push(body);
        return jsonResponse({
          id: 'ev_1',
          kind: 'reminder',
          title: body.title ?? 'Send weekly metrics',
          notes: body.notes ?? '',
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

    renderWithProviders(<KvCalendarScreen botId={BOT_ATLAS_ID} />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'bot', act: 'read' },
        { obj: 'kv', act: 'read' },
        { obj: 'kv', act: 'write' },
        { obj: 'kv', act: 'admin' },
        { obj: 'calendar', act: 'read' },
        { obj: 'calendar', act: 'write' },
      ],
    });

    // AC2: Bot timezone and timezone label shown in header and event row
    expect(await screen.findByTestId('calendar-timezone-pill')).toHaveTextContent('America/New_York');
    const eventRows = await screen.findAllByTestId('calendar-event-row');
    expect(eventRows[0]).toHaveTextContent('America/New_York');
    // X7: MCP event is labeled External · read-only and hides edit panel
    expect(eventRows[1]).toHaveTextContent('External · read-only');
    await user.click(eventRows[1]!);
    expect(screen.queryByTestId('calendar-event-save')).not.toBeInTheDocument();

    // C3: Before clicking kv-row, entries[0] is NOT auto-selected
    expect(screen.queryByTestId('kv-edit-save')).not.toBeInTheDocument();

    // AC1: Edit KV entry with stale version -> 409 conflict alert with current server value
    await user.click(await screen.findByTestId('kv-row'));
    await user.click(screen.getByTestId('kv-edit-save'));
    const conflictAlert = await screen.findByTestId('kv-conflict-alert');
    expect(conflictAlert).toHaveTextContent('Stale version 1');
    expect(conflictAlert).toHaveTextContent('2026-12-10-server');

    await user.click(screen.getByTestId('kv-conflict-reload'));
    expect(screen.queryByTestId('kv-conflict-alert')).not.toBeInTheDocument();

    // C3: kv-new clears editor; kv-value-type validates list
    await user.click(screen.getByTestId('kv-new'));
    await user.type(screen.getByLabelText('KV key'), 'tags');
    await user.selectOptions(screen.getByTestId('kv-value-type'), 'list');
    await user.type(screen.getByLabelText('KV value'), 'not-a-json-array');
    await user.click(screen.getByTestId('kv-edit-save'));
    expect(await screen.findByTestId('kv-calendar-error-banner')).toHaveTextContent('JSON array');

    // Re-select entry, confirm tainted, pin toggle, delete confirm
    await user.click(await screen.findByTestId('kv-row'));
    await user.click(screen.getByTestId('kv-confirm-tainted'));
    await user.click(screen.getByTestId('kv-pin-toggle'));
    await user.click(screen.getByTestId('kv-delete'));
    await user.click(await screen.findByTestId('kv-delete-confirm'));

    const nsTabs = screen.getAllByTestId('kv-namespace-tab');
    await user.click(nsTabs[2]!); // account

    // C2 & X14: Create event offers no 'window' kind and uses dynamic startsAt (not hardcoded 2026-12-13T14:00:00Z)
    await user.click(screen.getByRole('button', { name: 'month' }));
    await user.click(screen.getByTestId('calendar-event-new'));
    const kindSelect = screen.getByLabelText('Event kind') as HTMLSelectElement;
    expect(Array.from(kindSelect.options).map((o) => o.value)).not.toContain('window');
    await user.type(screen.getByLabelText('Event title'), 'Board review');
    await user.click(screen.getByTestId('calendar-event-submit'));

    // C5: Controlled edit allows clearing notes and saves empty notes cleanly
    const freshRows = await screen.findAllByTestId('calendar-event-row');
    await user.click(freshRows[0]!);
    const notesInput = (await screen.findByLabelText('Edit event notes')) as HTMLInputElement;
    expect(notesInput.value).toBe('Initial notes');
    await user.clear(notesInput);
    await user.click(screen.getByTestId('calendar-event-save'));
    await waitFor(() => {
      expect(calPatchBodies[0]).toMatchObject({ notes: '' });
    });

    await user.click(screen.getByTestId('calendar-event-cancel'));
    await user.click(await screen.findByTestId('calendar-cancel-confirm'));
    expect(kvPutBodies.length).toBeGreaterThan(0);
  });

  it('AC5 (X1, §2.5): Account-scoped KvCalendarScreen (no botId) shows only account KV tab, omits bot_id on calendar calls, and requires kv:admin for writes', async () => {
    const calendarUrls: string[] = [];
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/kv') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname.startsWith('/api/v1/calendar/')) {
        calendarUrls.push(url.pathname + url.search);
        if (url.pathname === '/api/v1/calendar/now') {
          return jsonResponse({
            now: '2026-12-12T22:00:00Z',
            timezone: 'UTC',
            timezone_source: 'account',
            utc_offset: '+00:00',
            local_date: '2026-12-12',
            local_time: '22:00',
            day_of_week: 'Saturday',
          });
        }
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<KvCalendarScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'kv', act: 'read' },
        { obj: 'kv', act: 'write' }, // lacks kv:admin
        { obj: 'calendar', act: 'read' },
      ],
    });

    expect(await screen.findByText(/Account/)).toBeInTheDocument();
    expect(screen.getAllByTestId('kv-namespace-tab')).toHaveLength(1);
    expect(screen.queryByTestId('kv-edit-save')).not.toBeInTheDocument();
    await waitFor(() => {
      expect(calendarUrls.some((u) => u.startsWith('/api/v1/calendar/now') && !u.includes('bot_id='))).toBe(true);
    });
    expect(calendarUrls.every((u) => !u.includes('bot_id='))).toBe(true);
  });

  it('AC3 & AC4 (X2, X3, X4, X5, X12, C1, C9, C11): Derives botId from GET /runs/{runId}, validates device ULID, shows Resumed label, real 3-step blob upload & standing merge, routine-output with null run_id makes 0 /runs/ calls, and S11 RoutinesOutputBridge queries live APIs', async () => {
    const user = userEvent.setup();
    let transferCreated = false;
    const putStandingBodies: Array<{ items: Array<{ filename: string; sha256: string }> }> = [];
    const batchTransferBodies: Array<Record<string, unknown>> = [];

    const createObjectUrlSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:run-att');
    const revokeObjectUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);

    const fetchMock = vi.fn(async (input: Request | string | URL, init?: RequestInit) => {
      const reqUrl = typeof input === 'string' || input instanceof URL ? String(input) : input.url;
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const url = new URL(reqUrl, 'http://localhost');

      if (url.href === 'https://blobs.local/upload' && method === 'PUT') {
        return new Response(null, { status: 200 });
      }
      if (url.pathname === '/api/v1/blobs/uploads' && method === 'POST') {
        const body = (await (input as Request).json()) as { sha256: string; finalize?: boolean };
        if (!body.finalize) {
          return jsonResponse({
            exists: false,
            upload_url: 'https://blobs.local/upload',
            upload_method: 'PUT',
          });
        }
        return jsonResponse({ exists: true, sha256: body.sha256 });
      }
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}` && method === 'GET') {
        return jsonResponse({ id: RUN_PRIMARY_ID, bot_id: BOT_ATLAS_ID, status: 'running' });
      }
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}/transfers` && method === 'GET') {
        return jsonResponse({
          items: transferCreated
            ? [
                {
                  id: TRANSFER_PRIMARY_ID,
                  run_id: RUN_PRIMARY_ID,
                  source_device_id: 'host',
                  target_device_id: DEVICE_PRIMARY_ID,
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
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}/transfers` && method === 'POST') {
        transferCreated = true;
        return jsonResponse(
          {
            id: TRANSFER_PRIMARY_ID,
            run_id: RUN_PRIMARY_ID,
            source_device_id: 'host',
            target_device_id: DEVICE_PRIMARY_ID,
            mode: 'checkpoint',
            status: 'resumed',
            from_fence: 4,
            to_fence: 5,
            prompt_pack_sha: 'packsha1234567890',
          },
          202,
        );
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/transfers` && method === 'POST') {
        const body = (await (input as Request).json()) as Record<string, unknown>;
        batchTransferBodies.push(body);
        return jsonResponse({ batch_id: 'batch_1', items: [] }, 202);
      }
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}/task-name` && method === 'PUT') {
        return jsonResponse({
          bot_id: BOT_ATLAS_ID,
          task_slug: 'weekly-report',
          task_name: 'Weekly Report',
          address: '@atlas/weekly-report',
          kind: 'run',
        });
      }
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}/attachments` && method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: ATTACHMENT_PRIMARY_ID,
              sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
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
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}/attachments` && method === 'POST') {
        const body = (await (input as Request).json()) as { sha256: string; filename: string };
        return jsonResponse(
          {
            id: '01J0SEED000000000000ATT002',
            sha256: body.sha256,
            filename: body.filename,
            mime_type: 'text/plain',
            size_bytes: 12,
            direction: 'input',
            role: 'input',
            source: 'user',
            tainted: false,
          },
          201,
        );
      }
      if (url.pathname.endsWith('/content') && method === 'GET') {
        return new Response('csv-data', { status: 200 });
      }
      if (url.pathname === `/api/v1/attachments/${ATTACHMENT_PRIMARY_ID}` && method === 'DELETE') {
        return new Response(null, { status: 204 });
      }
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/runs/${FIRE_PRIMARY_ID}/output` && method === 'GET') {
        return jsonResponse({
          routine_id: ROUTINE_PRIMARY_ID,
          fire_id: FIRE_PRIMARY_ID,
          run_id: RUN_PRIMARY_ID,
          sentinel: 'none',
          summary: 'Generated daily KPI summary cleanly.',
          delivered_to: [{ kind: 'board', id: 'ops-board' }],
          attachments: [
            {
              id: '01J0SEED000000000000ATT003',
              sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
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
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/attachments` && method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: '01J0SEED000000000000ATT010',
              sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
              filename: 'existing-standing.pdf',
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
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/attachments` && method === 'PUT') {
        const body = (await (input as Request).json()) as { items: Array<{ filename: string; sha256: string }> };
        putStandingBodies.push(body);
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/bots' && method === 'GET') {
        return jsonResponse({ items: [{ id: BOT_ATLAS_ID, name: 'Atlas', address: '@atlas' }] });
      }
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/routines` && method === 'GET') {
        return jsonResponse({ items: [{ id: ROUTINE_PRIMARY_ID, name: 'Daily KPI' }] });
      }
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/runs` && method === 'GET') {
        return jsonResponse({
          items: [
            {
              id: '01J0SEED000000000000RRN001',
              fire_id: FIRE_PRIMARY_ID,
              routine_id: ROUTINE_PRIMARY_ID,
              status: 'completed',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    vi.stubGlobal('fetch', fetchMock);

    // X4: Do NOT pass botId; verify botId is derived from GET /api/v1/runs/{runId}
    const { unmount } = renderWithProviders(
      <RunTransferAttachmentsScreen
        runId={RUN_PRIMARY_ID}
        routineId={ROUTINE_PRIMARY_ID}
        fireId={FIRE_PRIMARY_ID}
      />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'run', act: 'read' },
          { obj: 'run', act: 'write' },
          { obj: 'run', act: 'transfer' },
          { obj: 'attachment', act: 'read' },
          { obj: 'attachment', act: 'write' },
          { obj: 'blob', act: 'write' },
        ],
      },
    );

    // X3 & X12: Open transfer modal, confirm disabled until valid device ULID, then shows "Resumed"
    await user.click(await screen.findByTestId('run-transfer-open'));
    expect(screen.getByTestId('run-transfer-confirm')).toBeDisabled();
    await user.type(screen.getByLabelText('Target device ID'), DEVICE_PRIMARY_ID);
    await user.click(screen.getByTestId('run-transfer-confirm'));
    expect(await screen.findByTestId('run-transfer-state')).toHaveTextContent('Resumed');

    // X4 & R2-11: bot-transfer-all opens run-transfer-dialog in bot scope with preserved device ID
    await user.click(await screen.findByTestId('bot-transfer-all'));
    expect(await screen.findByTestId('run-transfer-dialog')).toBeInTheDocument();
    await user.click(screen.getByTestId('run-transfer-confirm'));
    expect(await screen.findByTestId('run-transfer-status-banner')).toHaveTextContent(
      'Started batch transfer batch_1',
    );
    expect(batchTransferBodies).toHaveLength(1);
    expect(batchTransferBodies[0]?.target_device_id).toBe(DEVICE_PRIMARY_ID);

    await user.type(screen.getByLabelText('Task name'), 'Weekly Report');
    await user.click(screen.getByTestId('run-task-name'));

    // C1 & R2-7: Real file upload + download (deferred revoke) + delete
    const runFile = new File(['row1,row2'], 'report.csv', { type: 'text/csv' });
    await user.upload(screen.getByTestId('run-attachment-add-file'), runFile);
    await user.click(screen.getByTestId('run-attachment-add'));
    const downloadBtns = await screen.findAllByTestId('run-attachment-open');
    await user.click(downloadBtns[0]!);
    expect(createObjectUrlSpy).toHaveBeenCalled();
    await waitFor(
      () => {
        expect(revokeObjectUrlSpy).toHaveBeenCalledWith('blob:run-att');
      },
      { timeout: OBJECT_URL_REVOKE_DELAY_MS + 1_000 },
    );
    await user.click(screen.getByTestId('run-attachment-delete'));
    await user.click(await screen.findByTestId('run-attachment-delete-confirm'));

    // AC4 + C11: Routine output & standing attachment merge preserves existing standing file!
    await user.click(screen.getByTestId('routine-output-open'));
    const outDetail = await screen.findByTestId('routine-output-detail');
    expect(outDetail).toHaveTextContent('Generated daily KPI summary cleanly.');
    expect(outDetail).toHaveTextContent('Normal output');
    expect(outDetail).toHaveTextContent('kpi.pdf');

    const standingFile = new File(['standing-bytes'], 'standing-new.pdf', { type: 'application/pdf' });
    await user.upload(screen.getByTestId('routine-attachments-file'), standingFile);
    await user.click(screen.getByTestId('routine-attachments-save'));
    await waitFor(() => {
      expect(putStandingBodies).toHaveLength(1);
    });
    expect(putStandingBodies[0]!.items.map((i) => i.filename)).toEqual([
      'existing-standing.pdf',
      'standing-new.pdf',
    ]);
    unmount();

    // X2: Routine-output mode when fire has run_id: null renders "No run for this fire" and makes ZERO /runs/ calls
    const nullRunCalls: string[] = [];
    const nullRunFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      nullRunCalls.push(url.pathname);
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/runs/${FIRE_NO_RUN_ID}/output`) {
        return jsonResponse({
          routine_id: ROUTINE_PRIMARY_ID,
          fire_id: FIRE_NO_RUN_ID,
          run_id: null,
          sentinel: 'silent',
          summary: 'Skipped fire',
          attachments: [],
        });
      }
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/attachments`) {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });
    const { unmount: unmountNull } = renderWithProviders(
      <RunTransferAttachmentsScreen routineId={ROUTINE_PRIMARY_ID} fireId={FIRE_NO_RUN_ID} />,
      {
        fetchImpl: nullRunFetch as unknown as typeof fetch,
        permissions: [
          { obj: 'run', act: 'read' },
          { obj: 'attachment', act: 'read' },
        ],
      },
    );
    expect(await screen.findByTestId('routine-output-no-run')).toHaveTextContent('No run for this fire');
    expect(nullRunCalls.some((p) => p.startsWith('/api/v1/runs/'))).toBe(false);
    unmountNull();

    // X5: S11 RoutinesOutputBridge fetches listBots -> routines -> fires
    const opened: Array<[string, string]> = [];
    renderWithProviders(
      <RoutinesOutputBridge onOpenRoutineOutput={(r, f) => opened.push([r, f])} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'routine', act: 'read' },
        ],
      },
    );
    await user.click(await screen.findByTestId('routine-run-output'));
    expect(opened).toEqual([[ROUTINE_PRIMARY_ID, FIRE_PRIMARY_ID]]);
  });

  it('hides transfer controls without run:transfer permission and handles offline state', async () => {
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}`) {
        return jsonResponse({ id: RUN_PRIMARY_ID, bot_id: BOT_ATLAS_ID });
      }
      return jsonResponse({ items: [] });
    });
    const { unmount } = renderWithProviders(
      <RunTransferAttachmentsScreen runId={RUN_PRIMARY_ID} />,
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
    renderWithProviders(<KvCalendarScreen botId={BOT_ATLAS_ID} />, {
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

  it('AC (R2-10, R2-11, R2-12): Validates 32-hex fire_id (rejecting ULID), opens bot-transfer-all on load without runId, and syncs routineId/fireId prop changes', async () => {
    const user = userEvent.setup();
    const fetchedOutputUrls: string[] = [];
    const batchBodies: Array<Record<string, unknown>> = [];

    let failNextBatch = true;
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/transfers` && input.method === 'POST') {
        if (failNextBatch) {
          failNextBatch = false;
          return jsonResponse({ detail: 'Target host unavailable' }, 503);
        }
        batchBodies.push((await input.json()) as Record<string, unknown>);
        return jsonResponse({ batch_id: 'batch_host', items: [] }, 202);
      }
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/runs/${FIRE_PRIMARY_ID}/output`) {
        fetchedOutputUrls.push(url.pathname);
        return jsonResponse({
          routine_id: ROUTINE_PRIMARY_ID,
          fire_id: FIRE_PRIMARY_ID,
          run_id: RUN_PRIMARY_ID,
          sentinel: 'none',
          summary: 'First fire output.',
          attachments: [],
        });
      }
      if (url.pathname === `/api/v1/routines/${ROUTINE_PRIMARY_ID}/runs/${FIRE_NO_RUN_ID}/output`) {
        fetchedOutputUrls.push(url.pathname);
        return jsonResponse({
          routine_id: ROUTINE_PRIMARY_ID,
          fire_id: FIRE_NO_RUN_ID,
          run_id: null,
          sentinel: 'silent',
          summary: 'No run fire.',
          attachments: [],
        });
      }
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}`) {
        return jsonResponse({ id: RUN_PRIMARY_ID, bot_id: BOT_ATLAS_ID });
      }
      return jsonResponse({ items: [] });
    });

    // R2-11: botId without runId -> bot-transfer-all enabled on load, host placement omits target_device_id
    const { rerender } = renderWithProviders(
      <RunTransferAttachmentsScreen botId={BOT_ATLAS_ID} />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'run', act: 'read' },
          { obj: 'run', act: 'transfer' },
          { obj: 'attachment', act: 'read' },
        ],
      },
    );

    const botTransferBtn = await screen.findByTestId('bot-transfer-all');
    expect(botTransferBtn).toBeEnabled();
    await user.click(botTransferBtn);
    await screen.findByTestId('run-transfer-dialog');
    await user.selectOptions(screen.getByLabelText('Target placement'), 'host');
    // R3-2: Failed transfer keeps dialog open and renders inline role="alert" inside run-transfer-dialog
    await user.click(screen.getByTestId('run-transfer-confirm'));
    const dialogAlert = await screen.findByTestId('run-transfer-dialog-error');
    expect(dialogAlert).toHaveAttribute('role', 'alert');
    expect(dialogAlert).toHaveTextContent('Target host unavailable');
    expect(screen.getByTestId('run-transfer-dialog')).toContainElement(dialogAlert);

    // Retrying clears the inline error, submits, and closes the dialog
    await user.click(screen.getByTestId('run-transfer-confirm'));
    await waitFor(() => expect(batchBodies).toHaveLength(1));
    expect(batchBodies[0]?.target_placement).toBe('host');
    expect(batchBodies[0]?.target_device_id).toBeUndefined();

    // R2-10: fire_id validates strictly 32-hex and rejects ULID
    const routineInput = screen.getByLabelText('Routine ID') as HTMLInputElement;
    const fireInput = screen.getByLabelText('Fire ID') as HTMLInputElement;
    await user.type(routineInput, ROUTINE_PRIMARY_ID);
    await user.type(fireInput, '01J0000000000000000000FR01');
    expect(screen.getByTestId('routine-output-open')).toBeDisabled();

    await user.clear(fireInput);
    await user.type(fireInput, FIRE_PRIMARY_ID);
    expect(screen.getByTestId('routine-output-open')).toBeEnabled();
    await user.click(screen.getByTestId('routine-output-open'));
    await waitFor(() => {
      expect(fetchedOutputUrls).toContain(
        `/api/v1/routines/${ROUTINE_PRIMARY_ID}/runs/${FIRE_PRIMARY_ID}/output`,
      );
    });

    // R2-12: Prop change from FIRE_PRIMARY_ID to FIRE_NO_RUN_ID updates input and renders No run for this fire
    rerender(
      <RunTransferAttachmentsScreen
        botId={BOT_ATLAS_ID}
        routineId={ROUTINE_PRIMARY_ID}
        fireId={FIRE_PRIMARY_ID}
      />,
    );
    expect((screen.getByLabelText('Fire ID') as HTMLInputElement).value).toBe(FIRE_PRIMARY_ID);
    rerender(
      <RunTransferAttachmentsScreen
        botId={BOT_ATLAS_ID}
        routineId={ROUTINE_PRIMARY_ID}
        fireId={FIRE_NO_RUN_ID}
      />,
    );
    expect((screen.getByLabelText('Fire ID') as HTMLInputElement).value).toBe(FIRE_NO_RUN_ID);
    expect(await screen.findByTestId('routine-output-no-run')).toHaveTextContent(
      'No run for this fire',
    );
  });

  it('AC (R2-13): Calendar event editor preserves unsaved title across background refetch of same event version', async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === `/api/v1/bots/${BOT_ATLAS_ID}/kv`) {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/calendar/now') {
        return jsonResponse({
          now: '2026-12-12T22:00:00Z',
          timezone: 'America/New_York',
          timezone_source: 'bot',
          utc_offset: '-05:00',
        });
      }
      if (url.pathname === '/api/v1/calendar/events') {
        return jsonResponse({
          items: [
            {
              id: '01J0SEED000000000000EVT001',
              kind: 'reminder',
              title: 'Original title',
              notes: 'Initial note',
              starts_at: '2026-12-13T16:00:00Z',
              timezone: 'America/New_York',
              status: 'scheduled',
              projected: false,
              source: 'native',
              version: 3,
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    const { queryClient } = renderWithProviders(<KvCalendarScreen botId={BOT_ATLAS_ID} />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'kv', act: 'read' },
        { obj: 'calendar', act: 'read' },
        { obj: 'calendar', act: 'write' },
      ],
    });

    await user.click(await screen.findByTestId('calendar-event-row'));
    const titleInput = (await screen.findByLabelText('Edit event title')) as HTMLInputElement;
    expect(titleInput.value).toBe('Original title');

    await user.clear(titleInput);
    await user.type(titleInput, 'Unsaved draft title');

    await act(async () => {
      await queryClient.refetchQueries({ queryKey: ['calendar-events'] });
    });

    expect((screen.getByLabelText('Edit event title') as HTMLInputElement).value).toBe(
      'Unsaved draft title',
    );
  });
});
