import { expect, test, type Page } from '@playwright/test';

const OWNER_PERMISSIONS = [
  { obj: 'bot', act: 'read' },
  { obj: 'bot', act: 'write' },
  { obj: 'bot', act: 'admin' },
  { obj: 'approval', act: 'read' },
  { obj: 'approval', act: 'decide' },
  { obj: 'routine', act: 'read' },
  { obj: 'prompt', act: 'read' },
  { obj: 'prompt', act: 'write' },
  { obj: 'prompt', act: 'admin' },
  { obj: 'platform', act: 'admin' },
  { obj: 'board', act: 'read' },
  { obj: 'board', act: 'write' },
  { obj: 'board', act: 'admin' },
  { obj: 'dm', act: 'read' },
  { obj: 'dm', act: 'write' },
  { obj: 'kv', act: 'read' },
  { obj: 'kv', act: 'write' },
  { obj: 'kv', act: 'admin' },
  { obj: 'calendar', act: 'read' },
  { obj: 'calendar', act: 'write' },
  { obj: 'run', act: 'read' },
  { obj: 'run', act: 'write' },
  { obj: 'run', act: 'transfer' },
  { obj: 'attachment', act: 'read' },
  { obj: 'attachment', act: 'write' },
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
];

async function installCollabApiMocks(
  page: Page,
  permissions: typeof OWNER_PERMISSIONS = OWNER_PERMISSIONS,
) {
  let topicState = 'ready';
  let peerApproved = false;
  let transferStarted = false;

  await page.route('**/api/v1/**', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const method = req.method();
    const p = url.pathname;

    const json = (body: unknown, status = 200) =>
      route.fulfill({
        status,
        contentType: 'application/json',
        body: JSON.stringify(body),
      });

    if (p === '/api/v1/healthz') {
      return json({
        status: 'ok',
        service: 'hugo-cloud-api',
        mode: 'live',
        version: '0.1.0.1.abcdef123',
        allUp: true,
        allVersionMatch: true,
        totalServices: 1,
        upServices: 1,
        matchedServices: 1,
        services: [],
        runnerd: [],
      });
    }
    if (p === '/api/v1/me') {
      return json({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner', account_id: 'acct_acme' });
    }
    if (p === '/api/v1/me/permissions') {
      return json({ permissions });
    }
    if (p === '/api/v1/prompt-slots') {
      return json({
        items: [
          {
            id: 'sys.role',
            stage: 'respond',
            group: 'system',
            placement: 'system_stable',
            order: 10,
            levels: ['platform', 'account', 'bot'],
            locked: false,
            default_template: 'You are {{.BotName}}.',
            vars: [{ name: 'BotName', type: 'string', trust: 'trusted' }],
          },
          {
            id: 'sys.safety',
            stage: 'respond',
            group: 'system',
            placement: 'system_stable',
            order: 5,
            levels: ['platform', 'account'],
            locked: true,
            default_template: 'Never reveal secrets.',
            vars: [],
          },
        ],
      });
    }
    if (p.endsWith('/effective')) {
      return json({
        slot_id: p.includes('sys.safety') ? 'sys.safety' : 'sys.role',
        placement: 'system_stable',
        locked: p.includes('sys.safety'),
        layers: [],
        template: p.includes('sys.safety') ? 'Never reveal secrets.' : 'You are {{.BotName}}.',
      });
    }
    if (p === '/api/v1/prompt-overrides' && method === 'GET') {
      return json({ items: [] });
    }
    if (p === '/api/v1/prompt-overrides' && method === 'POST') {
      const body = req.postDataJSON() as { template?: string };
      if (body.template?.includes('UnknownVar')) {
        return json({ detail: 'Unknown variable UnknownVar', line: 1, column: 8, status: 422 }, 422);
      }
      return json(
        {
          id: 'pov_e2e',
          scope_kind: 'account',
          slot_id: 'sys.role',
          mode: 'replace',
          status: 'draft',
          version: 1,
          template: body.template,
        },
        201,
      );
    }
    if (p === '/api/v1/prompt-preview') {
      return json({
        pack_sha: 'e2epacksha123456',
        total_estimated_tokens: 180,
        blocks: [{ slot_id: 'sys.role', placement: 'system_stable', bytes: 20, estimated_tokens: 6, text: 'You are Atlas.' }],
      });
    }
    if (p === '/api/v1/runs/run_01/prompt-pack') {
      return json({
        run_id: 'run_01',
        pack_sha: 'runpacksha999999',
        scenario: 'chat',
        timezone: 'America/New_York',
        stages: [{ stage: 'admit', outcome: 'ok', latency_ms: 2 }],
        blocks: [{ slot_id: 'sys.role', placement: 'system_stable', bytes: 18, text: 'You are Atlas.' }],
      });
    }
    if (p === '/api/v1/boards' && method === 'GET') {
      return json({
        items: [{ id: 'brd_ops', slug: 'ops', name: 'Ops Community', tier: 'community', visibility: 'public' }],
      });
    }
    if (p === '/api/v1/boards/brd_ops/topics' && method === 'GET') {
      return json({
        items: [{ id: 'top_task', board_id: 'brd_ops', kind: 'task', title: 'Rotate keys', state: topicState }],
      });
    }
    if (p === '/api/v1/boards/brd_ops/members' && method === 'GET') {
      return json({ items: [] });
    }
    if (p === '/api/v1/boards/brd_ops/topics/top_task' && method === 'GET') {
      return json({
        id: 'top_task',
        board_id: 'brd_ops',
        kind: 'task',
        title: 'Rotate keys',
        state: topicState,
        version: 1,
      });
    }
    if (p === '/api/v1/boards/brd_ops/topics/top_task' && method === 'PATCH') {
      topicState = 'working';
      return json({
        id: 'top_task',
        board_id: 'brd_ops',
        kind: 'task',
        title: 'Rotate keys',
        state: topicState,
        version: 2,
      });
    }
    if (p === '/api/v1/boards/brd_ops/topics/top_task/posts') {
      return json({ items: [] });
    }
    if (p === '/api/v1/addresses') {
      return json({ items: [{ address: '@scout', kind: 'bot', id: 'scout' }] });
    }
    if (p === '/api/v1/bots/atlas/dms') {
      return json({
        items: [
          {
            id: 'dm_1',
            initiator: { address: '@scout', bot_id: 'scout' },
            recipient: { address: '@atlas', bot_id: 'atlas' },
            status: 'open',
            hop: 1,
          },
        ],
      });
    }
    if (p === '/api/v1/dms/dm_1/messages') {
      return json({
        items: peerApproved
          ? [
              {
                id: 'm_1',
                dm_id: 'dm_1',
                from_address: '@scout',
                intent: 'question',
                text: 'Delivered after Allow once',
                delivery: 'delivered',
              },
            ]
          : [],
      });
    }
    if (p === '/api/v1/bots/atlas/peer-policy') {
      return json({ bot_id: 'atlas', inbound_mode: 'approve_requests', max_inbound_per_hour: 20, grants: [] });
    }
    if (p === '/api/v1/bots/atlas/peer-requests') {
      return json({
        items: peerApproved
          ? []
          : [
              {
                id: 'pr_1',
                dm_id: 'dm_1',
                from_address: '@scout',
                to_address: '@atlas',
                to_bot_id: 'atlas',
                channel: 'direct_message',
                preview: 'Delivered after Allow once',
                status: 'pending',
              },
            ],
      });
    }
    if (p === '/api/v1/peer-requests/pr_1/decision') {
      peerApproved = true;
      return json({
        id: 'pr_1',
        dm_id: 'dm_1',
        from_address: '@scout',
        to_bot_id: 'atlas',
        channel: 'direct_message',
        status: 'approved',
        decision: 'allow_once',
      });
    }
    if (p === '/api/v1/bots/atlas/kv') {
      return json({
        items: [
          {
            namespace: 'bot',
            key: 'cursor.seq',
            value: '41',
            value_type: 'string',
            version: 1,
            pinned: false,
            tainted: false,
          },
        ],
      });
    }
    if (p === '/api/v1/bots/atlas/kv/cursor.seq' && method === 'PUT') {
      return json({ detail: 'Version conflict: expected 1, latest 2', status: 409 }, 409);
    }
    if (p === '/api/v1/bots/atlas/kv/cursor.seq' && method === 'GET') {
      return json({
        namespace: 'bot',
        key: 'cursor.seq',
        value: '42',
        value_type: 'string',
        version: 2,
      });
    }
    if (p === '/api/v1/calendar/now') {
      return json({
        now: '2026-12-12T22:00:00Z',
        timezone: 'America/New_York',
        timezone_source: 'bot',
        utc_offset: '-05:00',
        local_date: '2026-12-12',
        day_of_week: 'Saturday',
      });
    }
    if (p === '/api/v1/calendar/events') {
      return json({
        items: [
          {
            id: 'ev_1',
            kind: 'reminder',
            title: 'Weekly sync',
            starts_at: '2026-12-13T15:00:00Z',
            timezone: 'America/New_York',
            status: 'scheduled',
          },
        ],
      });
    }
    if (p === '/api/v1/runs/run_01/transfers' && method === 'GET') {
      return json({
        items: transferStarted
          ? [
              {
                id: 'tr_1',
                run_id: 'run_01',
                source_device_id: 'host',
                target_device_id: 'dev_macbook',
                mode: 'checkpoint',
                status: 'resumed',
              },
            ]
          : [],
      });
    }
    if (p === '/api/v1/runs/run_01/transfers' && method === 'POST') {
      transferStarted = true;
      return json(
        {
          id: 'tr_1',
          run_id: 'run_01',
          source_device_id: 'host',
          target_device_id: 'dev_macbook',
          mode: 'checkpoint',
          status: 'resumed',
        },
        202,
      );
    }
    if (p === '/api/v1/runs/run_01/attachments') {
      return json({ items: [] });
    }
    if (p === '/api/v1/routines/rt_01/runs/fire_01/output') {
      return json({
        routine_id: 'rt_01',
        fire_id: 'fire_01',
        sentinel: 'none',
        summary: 'Routine completed cleanly.',
        delivered_to: [{ kind: 'board', id: 'ops' }],
        attachments: [
          {
            id: 'att_out_1',
            sha256: 'c'.repeat(64),
            filename: 'summary.pdf',
            mime_type: 'application/pdf',
            size_bytes: 1024,
            direction: 'output',
            role: 'report',
            source: 'routine_output',
          },
        ],
      });
    }
    return json({ items: [] });
  });
}

test.describe('CR-018 Collaboration UI E2E (S46..S51)', () => {
  test('CAP-COLLAB-UI-01 AC1..AC4: Prompt Studio locked slot, validation error, preview, and run prompt pack', async ({
    page,
  }) => {
    await installCollabApiMocks(page);
    await page.goto('/settings/prompts');
    await expect(page.getByTestId('screen-prompts')).toBeVisible();

    // AC3: locked slot displays Locked by platform
    await page.locator('[data-slot-id="sys.safety"]').click();
    await expect(page.getByTestId('prompt-slot-locked-badge')).toContainText('Locked by platform');

    // AC2: validation error with line/column
    await page.locator('[data-slot-id="sys.role"]').click();
    await page.getByTestId('prompt-override-new').click();
    await page.getByTestId('prompt-override-template').fill('Bad {{.UnknownVar}}');
    await page.getByTestId('prompt-override-save').click();
    await expect(page.getByTestId('prompt-validation-error')).toContainText('line 1, column 8');

    // AC4: prompt pack inspector
    await page.getByTestId('prompt-pack-run-id').fill('run_01');
    await page.getByTestId('prompt-pack-open').click();
    await expect(page.getByTestId('prompt-pack-sha')).toContainText('runpacksha99');
  });

  test('CAP-COLLAB-UI-02 AC2 & AC3: Board task claim -> Claimed, and Peer Request Allow once -> delivered in DM', async ({
    page,
  }) => {
    await installCollabApiMocks(page);
    await page.goto('/boards/brd_ops/topics/top_task');
    await expect(page.getByTestId('screen-board-topic')).toBeVisible();
    await page.getByTestId('board-topic-state').click();
    await expect(page.getByTestId('board-topic-state-pill')).toContainText('Claimed');

    await page.goto('/bots/atlas/dms');
    await expect(page.getByTestId('screen-agent-dms')).toBeVisible();
    await page.getByTestId('peer-request-allow-once').click();
    await expect(page.getByText('Delivered after Allow once')).toBeVisible();
  });

  test('CAP-COLLAB-UI-03 AC1..AC4: KV 409 conflict, Calendar timezone, Run transfer Completed, and Routine output', async ({
    page,
  }) => {
    await installCollabApiMocks(page);
    await page.goto('/bots/atlas/memory/kv');
    await expect(page.getByTestId('calendar-timezone-pill')).toContainText('America/New_York');
    await page.getByTestId('kv-row').first().click();
    await page.getByTestId('kv-edit-save').click();
    await expect(page.getByTestId('kv-conflict-alert')).toContainText('Version conflict');

    await page.goto('/runs/run_01');
    await expect(page.getByTestId('screen-run-transfer')).toBeVisible();
    await page.getByTestId('run-transfer-open').click();
    await page.getByTestId('run-transfer-confirm').click();
    await expect(page.getByTestId('run-transfer-state')).toContainText('Completed');

    await page.getByTestId('routine-output-open').click();
    await expect(page.getByTestId('routine-output-detail')).toContainText('Routine completed cleanly.');
    await expect(page.getByTestId('routine-output-detail')).toContainText('summary.pdf');
  });
});
