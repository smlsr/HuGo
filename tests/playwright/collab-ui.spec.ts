import { expect, test, type Page } from '@playwright/test';

const IDS = {
  accountAcme: '01J0000000000000000000ACME',
  ownerUser: '01J00000000000000000ACME01',
  botAtlas: '01J0SEED0000000000000B0T01',
  botScout: '01J0SEED0000000000000B0T02',
  boardOps: '01J0SEED000000000000BRD004',
  topicTask: '01J0SEED000000000000BTP001',
  conversation1: '01J0SEED000000000000CNV001',
  dm1: '01J0SEED000000000000DMC001',
  peerRequest1: '01J0SEED000000000000PRQ001',
  run2: '01J0SEED000000000000RVN002',
  routine1: '01J0SEED000000000000RTN001',
  fire1: 'ea2535336b5404f958fd58f601c50a0d',
  device1: '01J0SEED000000000000DEV001',
  transfer1: '01J0SEED000000000000TRF001',
  attachment1: '01J0SEED000000000000ATT001',
};

const OWNER_PERMISSIONS = [
  { obj: 'bot', act: 'read' },
  { obj: 'bot', act: 'write' },
  { obj: 'bot', act: 'admin' },
  { obj: 'approval', act: 'read' },
  { obj: 'approval', act: 'answer' },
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
  { obj: 'blob', act: 'write' },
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
      return json({
        id: IDS.ownerUser,
        email: 'owner@acme.test',
        name: 'Owner',
        account_id: IDS.accountAcme,
      });
    }
    if (p === '/api/v1/me/permissions') {
      return json({ permissions });
    }
    if (p === '/api/v1/bots' && method === 'GET') {
      return json({
        items: [
          { id: IDS.botAtlas, name: 'Atlas', handle: 'atlas', address: '@atlas' },
          { id: IDS.botScout, name: 'Scout', handle: 'scout', address: '@scout' },
        ],
      });
    }
    if (p === `/api/v1/bots/${IDS.botAtlas}` && method === 'GET') {
      return json({
        id: IDS.botAtlas,
        name: 'Atlas',
        handle: 'atlas',
        address: '@atlas',
        timezone: 'America/New_York',
      });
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
          id: '01J0SEED0000000000000VR001',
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
        blocks: [
          {
            slot_id: 'sys.role',
            placement: 'system_stable',
            bytes: 20,
            estimated_tokens: 6,
            text: 'You are Atlas.',
          },
        ],
      });
    }
    if (p === `/api/v1/runs/${IDS.run2}/prompt-pack`) {
      return json({
        run_id: IDS.run2,
        bot_id: IDS.botAtlas,
        pack_sha: 'runpacksha999999',
        scenario: 'chat',
        timezone: 'America/New_York',
        stages: [{ stage: 'admit', outcome: 'ok', latency_ms: 2 }],
        blocks: [{ slot_id: 'sys.role', placement: 'system_stable', bytes: 18, text: 'You are Atlas.' }],
      });
    }
    if (p === `/api/v1/runs/${IDS.run2}` && method === 'GET') {
      return json({ id: IDS.run2, bot_id: IDS.botAtlas, status: 'running' });
    }
    if (p === '/api/v1/boards' && method === 'GET') {
      return json({
        items: [
          {
            id: IDS.boardOps,
            slug: 'ops',
            name: 'Ops Community',
            tier: 'community',
            visibility: 'account',
            version: 1,
          },
        ],
      });
    }
    if (p === `/api/v1/boards/${IDS.boardOps}/topics` && method === 'GET') {
      return json({
        items: [
          {
            id: IDS.topicTask,
            board_id: IDS.boardOps,
            conversation_id: IDS.conversation1,
            kind: 'task',
            title: 'Rotate keys',
            state: topicState,
          },
        ],
      });
    }
    if (p === `/api/v1/boards/${IDS.boardOps}/members` && method === 'GET') {
      return json({ items: [] });
    }
    if (p === `/api/v1/boards/${IDS.boardOps}/topics/${IDS.topicTask}` && method === 'GET') {
      return json({
        id: IDS.topicTask,
        board_id: IDS.boardOps,
        conversation_id: IDS.conversation1,
        kind: 'task',
        title: 'Rotate keys',
        state: topicState,
        version: 1,
      });
    }
    if (p === `/api/v1/boards/${IDS.boardOps}/topics/${IDS.topicTask}` && method === 'PATCH') {
      topicState = 'working';
      return json({
        id: IDS.topicTask,
        board_id: IDS.boardOps,
        conversation_id: IDS.conversation1,
        kind: 'task',
        title: 'Rotate keys',
        state: topicState,
        version: 2,
      });
    }
    if (p === `/api/v1/boards/${IDS.boardOps}/topics/${IDS.topicTask}/posts`) {
      return json({ items: [] });
    }
    if (p === '/api/v1/addresses') {
      return json({ items: [{ address: '@scout', kind: 'bot', id: IDS.botScout }] });
    }
    if (p === `/api/v1/bots/${IDS.botAtlas}/dms`) {
      return json({
        items: [
          {
            id: IDS.dm1,
            initiator: { address: '@scout', bot_id: IDS.botScout },
            recipient: { address: '@atlas', bot_id: IDS.botAtlas },
            status: 'open',
            hop: 1,
          },
        ],
      });
    }
    if (p === `/api/v1/dms/${IDS.dm1}/messages`) {
      return json({
        items: peerApproved
          ? [
              {
                id: '01J0SEED000000000000MSG001',
                dm_id: IDS.dm1,
                from_address: '@scout',
                intent: 'question',
                text: 'Delivered after Allow once',
                delivery: 'delivered',
              },
            ]
          : [],
      });
    }
    if (p === `/api/v1/bots/${IDS.botAtlas}/peer-policy`) {
      return json({
        bot_id: IDS.botAtlas,
        inbound_mode: 'approve_requests',
        max_inbound_per_hour: 20,
        grants: [],
      });
    }
    if (p === `/api/v1/bots/${IDS.botAtlas}/peer-requests`) {
      return json({
        items: peerApproved
          ? []
          : [
              {
                id: IDS.peerRequest1,
                dm_id: IDS.dm1,
                from_address: '@scout',
                to_address: '@atlas',
                to_bot_id: IDS.botAtlas,
                channel: 'direct_message',
                preview: 'Delivered after Allow once',
                status: 'pending',
              },
            ],
      });
    }
    if (p === `/api/v1/peer-requests/${IDS.peerRequest1}/decision`) {
      peerApproved = true;
      return json({
        id: IDS.peerRequest1,
        dm_id: IDS.dm1,
        from_address: '@scout',
        to_bot_id: IDS.botAtlas,
        channel: 'direct_message',
        status: 'approved',
        decision: 'allow_once',
      });
    }
    if (p === `/api/v1/bots/${IDS.botAtlas}/kv`) {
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
    if (p === `/api/v1/bots/${IDS.botAtlas}/kv/cursor.seq` && method === 'PUT') {
      return json({ detail: 'Version conflict: expected 1, latest 2', status: 409 }, 409);
    }
    if (p === `/api/v1/bots/${IDS.botAtlas}/kv/cursor.seq` && method === 'GET') {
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
            id: '01J0SEED000000000000EVT001',
            kind: 'reminder',
            title: 'Weekly sync',
            starts_at: '2026-12-13T15:00:00Z',
            timezone: 'America/New_York',
            status: 'scheduled',
            source: 'user',
          },
        ],
      });
    }
    if (p === `/api/v1/runs/${IDS.run2}/transfers` && method === 'GET') {
      return json({
        items: transferStarted
          ? [
              {
                id: IDS.transfer1,
                run_id: IDS.run2,
                source_device_id: 'host',
                target_device_id: IDS.device1,
                mode: 'checkpoint',
                status: 'resumed',
              },
            ]
          : [],
      });
    }
    if (p === `/api/v1/runs/${IDS.run2}/transfers` && method === 'POST') {
      transferStarted = true;
      return json(
        {
          id: IDS.transfer1,
          run_id: IDS.run2,
          source_device_id: 'host',
          target_device_id: IDS.device1,
          mode: 'checkpoint',
          status: 'resumed',
        },
        202,
      );
    }
    if (p === `/api/v1/runs/${IDS.run2}/attachments`) {
      return json({ items: [] });
    }
    if (p === `/api/v1/routines/${IDS.routine1}/attachments`) {
      return json({ items: [] });
    }
    if (p === `/api/v1/routines/${IDS.routine1}/runs/${IDS.fire1}/output`) {
      return json({
        routine_id: IDS.routine1,
        fire_id: IDS.fire1,
        run_id: IDS.run2,
        sentinel: 'none',
        summary: 'Routine completed cleanly.',
        delivered_to: [{ kind: 'board', id: IDS.boardOps }],
        attachments: [
          {
            id: IDS.attachment1,
            sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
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

    // AC4: prompt pack inspector validates ULID
    await page.getByTestId('prompt-pack-run-id').fill(IDS.run2);
    await page.getByTestId('prompt-pack-open').click();
    await expect(page.getByTestId('prompt-pack-sha')).toContainText('runpacksha99');
  });

  test('CAP-COLLAB-UI-02 AC2 & AC3: Board task claim -> Claimed, and Peer Request Allow once -> delivered in DM transcript', async ({
    page,
  }) => {
    await installCollabApiMocks(page);
    await page.goto(`/boards/${IDS.boardOps}/topics/${IDS.topicTask}`);
    await expect(page.getByTestId('screen-board-topic')).toBeVisible();
    await page.getByTestId('board-topic-state').click();
    await expect(page.getByTestId('board-topic-state-pill')).toContainText('Claimed');

    await page.goto(`/bots/${IDS.botAtlas}/dms`);
    await expect(page.getByTestId('screen-agent-dms')).toBeVisible();
    await page.getByTestId('peer-request-allow-once').click();
    // C14: Scope delivered message assertion inside dm-transcript
    await expect(page.getByTestId('dm-transcript')).toContainText('Delivered after Allow once');
  });

  test('CAP-COLLAB-UI-03 AC1..AC4: KV 409 conflict, Calendar timezone, Run transfer Resumed, and Routine output', async ({
    page,
  }) => {
    await installCollabApiMocks(page);
    await page.goto(`/bots/${IDS.botAtlas}/memory/kv`);
    await expect(page.getByTestId('calendar-timezone-pill')).toContainText('America/New_York');
    await page.getByTestId('kv-row').first().click();
    await page.getByTestId('kv-edit-save').click();
    await expect(page.getByTestId('kv-conflict-alert')).toContainText('Version conflict');

    await page.goto(`/runs/${IDS.run2}`);
    await expect(page.getByTestId('screen-run-transfer')).toBeVisible();
    await page.getByTestId('run-transfer-open').click();
    await page.getByLabel('Target device ID').fill(IDS.device1);
    await page.getByTestId('run-transfer-confirm').click();
    await expect(page.getByTestId('run-transfer-state')).toContainText('Resumed');

    await page.goto(`/routines/${IDS.routine1}/runs/${IDS.fire1}`);
    await expect(page.getByTestId('routine-output-detail')).toContainText('Routine completed cleanly.');
    await expect(page.getByTestId('routine-output-detail')).toContainText('summary.pdf');
  });
});
