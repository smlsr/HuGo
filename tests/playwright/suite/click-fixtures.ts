// Ticket: VER-PW-JOURNEYS
import type { Page, Route } from '@playwright/test';
import { SEED_IDS } from './helpers.js';

const NOW_ISO = new Date().toISOString();
const FUTURE_ISO = new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString();
const ACME_ACCOUNT_ID = '01J0000000000000000000ACME';
const BOT_SCOUT_ID = '01J0SEED0000000000000B0T02';
const BOT_LEDGER_ID = '01J0SEED0000000000000B0T03';

function json(route: Route, body: unknown, status = 200, headers?: Record<string, string>) {
  return route.fulfill({
    status,
    contentType: 'application/json',
    headers,
    body: JSON.stringify(body),
  });
}

function isWriteMethod(route: Route): boolean {
  const m = route.request().method();
  return m === 'POST' || m === 'PUT' || m === 'PATCH' || m === 'DELETE';
}

function readJsonBody<T = Record<string, unknown>>(route: Route): T {
  try {
    return (route.request().postDataJSON() ?? {}) as T;
  } catch {
    return {} as T;
  }
}

/**
 * Installs deterministic, non-mutating API route interceptors for `clicks.spec.ts`
 * so activating every clickable across Chromium, Firefox, and WebKit in parallel
 * never corrupts shared seed state and exercises conditional states (pending
 * approvals, MFA quick-entry, version drift, active teach/research runs, and G-083
 * terminal/files endpoints).
 */
export async function installClickFixture(
  page: Page,
  screen: string,
  testid: string,
): Promise<void> {
  if (screen === 'S22' && testid === 'settings-logout') {
    await page.route('**/api/v1/auth/logout', (r) => json(r, { ok: true }));
    return;
  }

  switch (screen) {
    case 'S01':
      await installS01Fixture(page, testid);
      return;
    case 'S02':
      await installS02Fixture(page);
      return;
    case 'S03':
      await installS03Fixture(page, testid);
      return;
    case 'S04':
      await installS04Fixture(page);
      return;
    case 'S05':
      await installS05Fixture(page);
      return;
    case 'S06':
      await installS06Fixture(page);
      return;
    case 'S07':
      await installS07Fixture(page);
      return;
    case 'S08':
      await installS08Fixture(page);
      return;
    case 'S09':
      await installS09Fixture(page);
      return;
    case 'S10':
      await installS10Fixture(page);
      return;
    case 'S11':
      await installS11Fixture(page);
      return;
    case 'S12':
      await installS12Fixture(page);
      return;
    case 'S13':
      await installS13Fixture(page);
      return;
    case 'S14':
      await installS14Fixture(page);
      return;
    case 'S15':
      await installS15Fixture(page, testid);
      return;
    case 'S16':
      await installS16Fixture(page);
      return;
    case 'S17':
      await installS17Fixture(page);
      return;
    case 'S18':
      await installS18Fixture(page);
      return;
    case 'S19':
      await installS19Fixture(page);
      return;
    case 'S20':
      await installS20Fixture(page);
      return;
    case 'S21':
      await installS21Fixture(page, testid);
      return;
    case 'S22':
      await installS22Fixture(page);
      return;
    case 'S23':
      await installS23Fixture(page);
      return;
    case 'S24':
      await installS24Fixture(page);
      return;
    case 'S25':
      await installS25Fixture(page);
      return;
    case 'S26':
      await installS26Fixture(page);
      return;
    case 'S27':
      await installS27Fixture(page);
      return;
    case 'S28':
      await installS28Fixture(page);
      return;
    case 'S29':
      await installS29Fixture(page);
      return;
    case 'S30':
      await installS30Fixture(page);
      return;
    case 'S31':
      await installS31Fixture(page);
      return;
    case 'S32':
      await installS32Fixture(page);
      return;
    case 'S33':
      await installS33Fixture(page);
      return;
    case 'S34':
      await installS34Fixture(page);
      return;
    case 'S35':
      await installS35Fixture(page);
      return;
    case 'S36':
      await installS36Fixture(page);
      return;
    case 'S37':
      await installS37Fixture(page);
      return;
    case 'S38':
      await installS38Fixture(page);
      return;
    case 'S39':
      await installS39Fixture(page);
      return;
    case 'S40':
      await installS40Fixture(page);
      return;
    case 'S41':
      await installS41Fixture(page);
      return;
    case 'S42':
      await installS42Fixture(page);
      return;
    case 'S43':
      await installS43Fixture(page);
      return;
    case 'S44':
      await installS44Fixture(page);
      return;
    case 'S45':
      await installS45Fixture(page);
      return;
    case 'S46':
      await installS46Fixture(page, testid);
      return;
    case 'S47':
      await installS47Fixture(page);
      return;
    case 'S48':
      await installS48Fixture(page, testid);
      return;
    case 'S49':
      await installS49Fixture(page);
      return;
    case 'S50':
      await installS50Fixture(page);
      return;
    case 'S51':
      await installS51Fixture(page, testid);
      return;
    case 'S52':
      await installS52Fixture(page);
      return;
    case 'S53':
      await installS53Fixture(page);
      return;
    case 'S54':
      await installS54Fixture(page);
      return;
    case 'S55':
      await installS55Fixture(page);
      return;
    case 'S56':
      await installS56Fixture(page);
      return;
    case 'S57':
      await installS57Fixture(page);
      return;
    case 'S58':
      await installS43Fixture(page);
      return;
    default:
      return;
  }
}

const PUBLIC_PROVIDERS = {
  items: [
    {
      idp: 'fake',
      provider_preset: 'fake',
      display_name: 'Enterprise SSO',
      start_url: '/api/v1/auth/sso/start?idp=fake',
      jit_provision: false,
    },
    {
      idp: 'google',
      provider_preset: 'google',
      display_name: 'Google',
      start_url: '/api/v1/auth/sso/start?idp=google',
      jit_provision: true,
    },
  ],
};

async function installS01Fixture(page: Page, testid: string): Promise<void> {
  if (
    testid === 'login-identifier-input' ||
    testid === 'login-password-input' ||
    testid === 'login-password-submit'
  ) {
    let signedIn = false;
    await page.route('**/api/v1/auth/providers*', (route) => json(route, PUBLIC_PROVIDERS));
    await page.route('**/api/v1/auth/password/login*', (route) => {
      signedIn = true;
      return json(route, {
        session_id: '01J0SESSION000000000000001',
        access_token: 'tok-password-ok',
        token_type: 'Bearer',
        expires_in: 900,
        expires_at: FUTURE_ISO,
        account_id: ACME_ACCOUNT_ID,
        user_id: '01J0USER000000000000000001',
      });
    });
    await page.route('**/api/v1/me/permissions*', (route) => {
      if (!signedIn) {
        return json(route, { code: 'unauthenticated', message: 'Sign in required' }, 401);
      }
      return json(route, {
        sub: 'user:01J0USER000000000000000001',
        account_id: ACME_ACCOUNT_ID,
        domain: `acct:${ACME_ACCOUNT_ID}`,
        role: 'owner',
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'bot', act: 'write' },
          { obj: 'channel', act: 'read' },
          { obj: 'approval', act: 'read' },
          { obj: 'self', act: 'read' },
        ],
      });
    });
    await page.route('**/api/v1/me', (route) => {
      if (!signedIn) {
        return json(route, { code: 'unauthenticated', message: 'Sign in required' }, 401);
      }
      return json(route, {
        id: '01J0USER000000000000000001',
        user_id: '01J0USER000000000000000001',
        sub: 'user:01J0USER000000000000000001',
        email: 'owner@acme.test',
        name: 'Acme Owner',
        display_name: 'Acme Owner',
        account_id: ACME_ACCOUNT_ID,
        account_slug: 'acme',
        acct: ACME_ACCOUNT_ID,
        domain: `acct:${ACME_ACCOUNT_ID}`,
        role: 'owner',
      });
    });
    await page.route('**/api/v1/bots', (route) =>
      json(route, {
        items: [
          {
            id: SEED_IDS.botId,
            name: 'atlas',
            summary: 'Operations assistant',
            status: 'active',
            approval_mode: 'ask',
            placement: 'cloud',
            default_conversation_id: SEED_IDS.conversationId,
          },
        ],
      }),
    );
    await page.route('**/api/v1/channels*', (route) => json(route, { items: [] }));
    await page.route('**/api/v1/approvals*', (route) => json(route, { items: [] }));
    return;
  }

  if (testid === 'login-google-retry') {
    let calls = 0;
    await page.route('**/api/v1/auth/providers*', (route) => {
      calls += 1;
      if (calls === 1) {
        return json(route, { title: 'Provider probe failed', detail: 'Temporary outage' }, 503);
      }
      return json(route, PUBLIC_PROVIDERS);
    });
    return;
  }

  if (testid === 'login-sso' || testid === 'login-google' || testid === 'login-error-retry') {
    await page.route('**/api/v1/auth/providers*', (route) => json(route, PUBLIC_PROVIDERS));
    await page.route('**/api/v1/auth/sso/start*', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'text/html',
        body: '<!doctype html><html><body><main data-testid="fake-idp-redirect">Redirected to OIDC IdP</main></body></html>',
      }),
    );
    return;
  }

  if (testid === 'login-account-pick') {
    let chosen = false;
    await page.route('**/api/v1/auth/providers*', (route) => json(route, PUBLIC_PROVIDERS));
    await page.route('**/api/v1/auth/sso/callback*', (route) =>
      json(route, {
        chooser_ticket: 'tkt_multi_001',
        accounts: [
          { account_id: ACME_ACCOUNT_ID, name: 'Acme Robotics', slug: 'acme', role: 'owner' },
          { account_id: '01J0000000000000000000GLOB', name: 'Globex Corp', slug: 'globex', role: 'member' },
        ],
      }),
    );
    await page.route('**/api/v1/auth/choose-account*', (route) => {
      chosen = true;
      return json(route, {
        access_token: 'tok-chooser-ok',
        account_id: ACME_ACCOUNT_ID,
        user_id: 'usr-multi',
      });
    });
    await page.route('**/api/v1/me/permissions*', (route) => {
      if (!chosen) {
        return json(route, { code: 'unauthenticated', message: 'Sign in required' }, 401);
      }
      return json(route, {
        account_id: ACME_ACCOUNT_ID,
        role: 'owner',
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'bot', act: 'write' },
          { obj: 'channel', act: 'read' },
          { obj: 'approval', act: 'read' },
          { obj: 'self', act: 'read' },
        ],
      });
    });
    await page.route('**/api/v1/me', (route) => {
      if (!chosen) {
        return json(route, { code: 'unauthenticated', message: 'Sign in required' }, 401);
      }
      return json(route, {
        id: 'usr-multi',
        email: 'multi@acme.test',
        name: 'Multi-Workspace Member',
        account_id: ACME_ACCOUNT_ID,
        account_slug: 'acme',
        role: 'owner',
      });
    });
    await page.route('**/api/v1/bots', (route) =>
      json(route, {
        items: [
          {
            id: SEED_IDS.botId,
            name: 'atlas',
            summary: 'Operations assistant',
            status: 'active',
            approval_mode: 'ask',
            placement: 'cloud',
            default_conversation_id: SEED_IDS.conversationId,
          },
        ],
      }),
    );
    await page.route('**/api/v1/channels*', (route) => json(route, { items: [] }));
    await page.route('**/api/v1/approvals*', (route) => json(route, { items: [] }));
    return;
  }

  if (testid.startsWith('app-auth-')) {
    const isDeepLink = testid === 'app-auth-open-app';
    await page.route('**/api/v1/auth/app/handoffs/*/complete*', (route) =>
      json(route, {
        handoff_id: '01J0HANDOFF000000000000001',
        exchange_code: 'exc_code_demo_001',
        manual_code: 'HUGO-4829-1053',
        state: 'state_key_demo_001',
        callback_url: isDeepLink
          ? 'hugo://auth/callback'
          : 'http://127.0.0.1:49152/auth/callback',
        callback_mode: isDeepLink ? 'deep_link' : 'loopback_post',
        expires_at: FUTURE_ISO,
      }),
    );
    await page.route('http://127.0.0.1:49152/auth/callback*', (route) =>
      route.abort('connectionrefused'),
    );
  }
}

async function installS02Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/bots/*/conversations*', (route) => {
    if (isWriteMethod(route)) {
      return json(route, { id: SEED_IDS.conversationId, bot_id: SEED_IDS.botId, title: 'Atlas Ops' }, 201);
    }
    return json(route, {
      items: [{ id: SEED_IDS.conversationId, bot_id: SEED_IDS.botId, title: 'Atlas Ops' }],
    });
  });
  await page.route('**/api/v1/bots', (route) => {
    if (isWriteMethod(route)) return json(route, { id: SEED_IDS.botId, name: 'atlas' }, 201);
    return json(route, {
      items: [
        {
          id: SEED_IDS.botId,
          name: 'atlas',
          summary: 'Operations assistant',
          status: 'active',
          approval_mode: 'ask',
          placement: 'cloud',
          unread_count: 1,
          attention: 'approval',
          default_conversation_id: SEED_IDS.conversationId,
        },
        {
          id: BOT_SCOUT_ID,
          name: 'scout',
          summary: 'Research specialist',
          status: 'idle',
          approval_mode: 'auto',
          placement: 'cloud',
          unread_count: 0,
          default_conversation_id: '01J0SEED000000000000C0NV02',
        },
      ],
    });
  });
  await page.route('**/api/v1/channels*', (route) =>
    json(route, {
      items: [
        {
          id: SEED_IDS.channelId,
          name: 'ops',
          routing: 'lead',
          lead_bot_id: SEED_IDS.botId,
          conversation_id: SEED_IDS.conversationId,
          members: [
            { member_kind: 'bot', member_id: SEED_IDS.botId },
            { member_kind: 'bot', member_id: BOT_SCOUT_ID },
          ],
          unread_count: 2,
        },
      ],
    }),
  );
  await page.route('**/api/v1/approvals*', (route) => json(route, { items: [] }));
}

async function installS03Fixture(page: Page, testid: string): Promise<void> {
  const botId = SEED_IDS.botId;
  const convId = SEED_IDS.conversationId;
  const runId = '01J0SEED000000000000RUN001';

  const messages: Array<Record<string, unknown>> = [
    {
      id: 'msg_001',
      kind: 'user',
      title: 'Check quarterly spend.',
      body: 'Check quarterly spend.',
      created_at: NOW_ISO,
    },
    {
      id: 'msg_002',
      kind: 'activity',
      run_id: runId,
      data: {
        call_id: 'tc_1',
        tool: 'billing__summary',
        kind: 'read',
        decision: 'allow',
        outcome: 'ok',
        summary: 'Fetched Q3 billing ledger',
        duration_ms: 85,
      },
      created_at: NOW_ISO,
    },
    {
      id: 'msg_003',
      kind: 'assistant',
      run_id: runId,
      resolved_model: 'cloud:anthropic/claude-sonnet-4-5',
      title: 'Reviewed Q3 billing ledger.',
      body: 'Reviewed Q3 billing ledger.',
      created_at: NOW_ISO,
    },
  ];

  await page.route(`**/api/v1/bots/${botId}`, (route) =>
    json(route, {
      id: botId,
      name: 'atlas',
      approval_mode: 'ask',
      placement: 'cloud',
      models: { main: { engine: 'anthropic', model: 'claude-sonnet-4-5' } },
      model_selection: { mode: 'cloud' },
      version: 1,
    }),
  );

  await page.route(`**/api/v1/bots/${botId}/conversations*`, (route) => {
    if (route.request().method() === 'POST') {
      return json(route, { id: '01J0SEED000000000000C0NV99', bot_id: botId, title: 'New chat' }, 201);
    }
    return json(route, {
      items: [{ id: convId, bot_id: botId, title: 'Atlas Ops' }],
    });
  });

  await page.route(`**/api/v1/conversations/${convId}/messages*`, (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ text?: string; body?: string; content?: string }>(route);
      const text = body.text ?? body.body ?? body.content ?? 'Ping from suite';
      messages.push({ id: 'msg_sent_001', kind: 'user', title: text, body: text, created_at: NOW_ISO });
      return json(
        route,
        {
          id: 'msg_sent_001',
          run_id: runId,
          resolved_model: 'cloud:anthropic/claude-sonnet-4-5',
          conversation_id: convId,
        },
        200,
        { 'X-Hugo-Message-Id': 'msg_sent_001', 'X-Hugo-Run-Id': runId },
      );
    }
    return json(route, { items: messages });
  });

  let resolveCancelGate: ((reason: 'cancelled' | 'closed') => void) | null = null;
  let cancelGateResolved = false;
  const cancelGate = new Promise<'cancelled' | 'closed'>((resolve) => {
    resolveCancelGate = (reason) => {
      if (cancelGateResolved) return;
      cancelGateResolved = true;
      resolve(reason);
    };
  });
  page.once('close', () => resolveCancelGate?.('closed'));

  await page.route(`**/api/v1/runs/${runId}/events*`, async (route) => {
    if (testid === 'run-cancel') {
      const outcome = await Promise.race([
        cancelGate,
        new Promise<'closed'>((resolve) => setTimeout(() => resolve('closed'), 10_000)),
      ]);
      if (outcome === 'closed') {
        await route.abort().catch(() => {});
        return;
      }
      const cancelledEvent = {
        account_id: ACME_ACCOUNT_ID,
        device_id: SEED_IDS.deviceId,
        seq: 1,
        fence: 1,
        at: NOW_ISO,
        bot_id: botId,
        conversation_id: convId,
        run_id: runId,
        type: 'run.cancelled',
        data: { run_id: runId, status: 'cancelled' },
      };
      await route
        .fulfill({
          status: 200,
          contentType: 'text/event-stream',
          body: `data: ${JSON.stringify(cancelledEvent)}\n\n`,
        })
        .catch(() => {});
      return;
    }

    const events = [
      {
        account_id: ACME_ACCOUNT_ID,
        device_id: SEED_IDS.deviceId,
        seq: 1,
        fence: 1,
        at: NOW_ISO,
        bot_id: botId,
        conversation_id: convId,
        run_id: runId,
        type: 'tool.started',
        data: { call_id: 'tc_1', tool: 'billing__summary', kind: 'read', decision: 'allow', summary: 'Fetching Q3 billing' },
      },
      {
        account_id: ACME_ACCOUNT_ID,
        device_id: SEED_IDS.deviceId,
        seq: 2,
        fence: 1,
        at: NOW_ISO,
        bot_id: botId,
        conversation_id: convId,
        run_id: runId,
        type: 'tool.finished',
        data: { call_id: 'tc_1', tool: 'billing__summary', kind: 'read', decision: 'allow', outcome: 'ok', summary: 'Fetched Q3 billing ledger', duration_ms: 85 },
      },
      {
        account_id: ACME_ACCOUNT_ID,
        device_id: SEED_IDS.deviceId,
        seq: 3,
        fence: 1,
        at: NOW_ISO,
        bot_id: botId,
        conversation_id: convId,
        run_id: runId,
        type: 'run.delta',
        data: { run_id: runId, status: 'done', kind: 'text', text: 'Fetched Q3 billing summary.' },
      },
    ];
    return route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: events.map((e) => `data: ${JSON.stringify(e)}\n\n`).join(''),
    });
  });

  await page.route(`**/api/v1/runs/${runId}/usage*`, (route) =>
    json(route, {
      run_id: runId,
      cloud_billed: {
        events: 1,
        tokens: { input_tokens: 1200, output_tokens: 450, total_tokens: 1650 },
        billed_cost_micros: 12500,
        estimated_provider_cost_micros: 10000,
      },
      byok: {
        events: 0,
        tokens: { input_tokens: 0, output_tokens: 0, total_tokens: 0 },
        billed_cost_micros: 0,
        estimated_provider_cost_micros: 0,
      },
      local: {
        events: 0,
        tokens: { input_tokens: 0, output_tokens: 0, total_tokens: 0 },
        billed_cost_micros: 0,
        estimated_provider_cost_micros: 0,
      },
      platform_included: {
        events: 0,
        tokens: { input_tokens: 0, output_tokens: 0, total_tokens: 0 },
        billed_cost_micros: 0,
        estimated_provider_cost_micros: 0,
      },
      by_call_kind: {},
      total_events: 1,
      total_tokens: { input_tokens: 1200, output_tokens: 450, total_tokens: 1650 },
      total_billed_micros: 12500,
      total_estimated_provider_micros: 10000,
      items: [],
    }),
  );

  await page.route(`**/api/v1/runs/${runId}/cancel*`, (route) => {
    resolveCancelGate?.('cancelled');
    return json(route, { id: runId, status: 'cancelled' });
  });
  await page.route(`**/api/v1/runs/${runId}`, (route) =>
    json(route, {
      id: runId,
      conversation_id: convId,
      status: testid === 'run-cancel' ? 'running' : 'done',
      resolved_model: 'cloud:anthropic/claude-sonnet-4-5',
    }),
  );

  await page.route('**/api/v1/model-profiles*', (route) => {
    if (route.request().method() === 'POST') {
      return json(
        route,
        {
          id: '01J0PROF000000000000000099',
          slug: 'inline-fast',
          name: 'Inline Fast',
          scope: 'account',
          instructions: 'Prefer fast low-cost models',
          fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5',
          default_reasoning_effort: 'medium',
          is_default: false,
          locked_by_org: false,
          version: 1,
          created_at: NOW_ISO,
          updated_at: NOW_ISO,
        },
        201,
      );
    }
    return json(route, {
      items: [
        {
          id: '01J0PROF000000000000000001',
          slug: 'balanced-default',
          name: 'Balanced Default',
          scope: 'account',
          description: 'Balance cost and quality',
          instructions: 'Balance cost and quality',
          fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5',
          default_reasoning_effort: 'medium',
          is_default: true,
          locked_by_org: false,
          version: 1,
          created_at: NOW_ISO,
          updated_at: NOW_ISO,
        },
      ],
    });
  });

  await page.route('**/api/v1/model-policy/effective*', (route) =>
    json(route, {
      lock_mode: 'unrestricted',
      allowed_modes: ['cloud', 'profile', 'manual'],
      allow_local_byok: true,
      allow_custom_profile_text: true,
      max_reasoning_effort: 'max',
      max_cost_tier: 'unlimited',
      applied_policy_ids: ['pol-default'],
    }),
  );

  await page.route('**/api/v1/inference/models*', (route) =>
    json(route, {
      items: [
        {
          id: 'claude-sonnet-4-5',
          provider: 'anthropic',
          display_name: 'Claude Sonnet 4.5',
          context_window: 200000,
          vision: true,
          tool_calls: true,
          reasoning_effort: true,
          input_per_mtok_micros: 3_000_000,
          output_per_mtok_micros: 15_000_000,
          cost_tier: 'standard',
        },
        {
          id: 'grok-4',
          provider: 'xai',
          display_name: 'Grok 4',
          context_window: 131072,
          vision: true,
          tool_calls: true,
          reasoning_effort: true,
          input_per_mtok_micros: 3_000_000,
          output_per_mtok_micros: 15_000_000,
          cost_tier: 'standard',
        },
      ],
    }),
  );

  await page.route('**/api/v1/blobs/uploads*', (route) =>
    json(route, {
      blob_id: 'blob_001',
      sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
      upload_url: '/fake/blob-upload/blob_001',
      upload_headers: {},
      status: 'finalized',
    }),
  );
  await page.route('**/fake/blob-upload/**', (route) => route.fulfill({ status: 200, body: '' }));
}

async function installS04Fixture(page: Page): Promise<void> {
  const botId = SEED_IDS.botId;
  const convId = SEED_IDS.conversationId;

  await page.route('**/api/v1/approvals**', (route) => {
    if (route.request().method() === 'POST' && route.request().url().endsWith('/answer')) {
      const body = readJsonBody<{ answer?: string }>(route);
      return json(route, {
        id: SEED_IDS.approvalId,
        status: 'answered',
        answer: body.answer ?? 'allow_once',
      });
    }
    return json(route, {
      items: [
        {
          id: SEED_IDS.approvalId,
          kind: 'send',
          summary: 'Send Q3 report to ops@acme.test',
          status: 'open',
          detail: {
            origin: 'routine',
            routine_name: 'Morning Ops Routine',
            bot_id: botId,
            conversation_id: convId,
            tool: 'email__send',
            discovered_integration: {
              id: 'disc_linear',
              domain: 'linear.app',
              connector_kind: 'mcp',
              trust_tier: 'verified',
              discovery_source: 'well_known',
              status: 'discovered',
            },
          },
        },
      ],
    });
  });

  await page.route('**/api/v1/sign-in-requests**', (route) => {
    const url = route.request().url();
    if (url.endsWith('/mfa-code')) {
      return json(route, {
        request_id: 'sir_mfa_1',
        strategy: 'hitl_quick_entry',
        accepted: true,
        attempt: 1,
        attempts_remaining: 2,
        expires_at: FUTURE_ISO,
      });
    }
    if (url.endsWith('/take-over')) {
      return json(route, {
        id: 'sir_mfa_1',
        status: 'taken_over',
        handoff_mode: 'provider_live_view',
        live_view_url: '/fake/browser-mcp/live-view/lv_mfa',
        live_view_expires_at: FUTURE_ISO,
      });
    }
    return json(route, {
      items: [
        {
          id: 'sir_mfa_1',
          bot_id: botId,
          computer_id: SEED_IDS.computerId,
          site: 'apple.com',
          status: 'pending',
          reason: 'Enter 6-digit MFA code',
        },
      ],
    });
  });

  await page.route('**/api/v1/integrations/discover/*:decide', (route) => {
    const body = readJsonBody<{ decision?: string }>(route);
    const mode = body.decision === 'deny_and_force_browser' ? 'force_browser' : 'digital_preferred';
    return json(route, {
      integration: {
        id: 'disc_linear',
        domain: 'linear.app',
        connector_kind: 'mcp',
        trust_tier: 'verified',
        status: body.decision === 'approve' ? 'approved' : 'denied',
      },
      policy: {
        id: 'pol_linear',
        domain: 'linear.app',
        routing_mode: mode,
        updated_at: NOW_ISO,
      },
    });
  });
}

async function installS05Fixture(page: Page): Promise<void> {
  const botId = SEED_IDS.botId;
  let botState: Record<string, unknown> = {
    id: botId,
    name: 'atlas',
    handle: 'atlas',
    address: '@atlas',
    owner_user_id: SEED_IDS.ownerUserId,
    peer_card: 'Operations assistant',
    timezone: 'America/New_York',
    summary: 'Operations assistant',
    approval_mode: 'ask',
    placement: 'cloud',
    instructions: 'Always summarize cleanly.',
    models: {
      main: { engine: 'fake', model: 'fake-smart' },
      fast: { engine: 'fake', model: 'fake-smart' },
      computer: { engine: 'xai', model: 'grok-4' },
    },
    model_selection: { mode: 'cloud' },
    default_model_selection: { mode: 'cloud' },
    version: 1,
  };
  let grants = [
    { capability: 'web_search', granted: true, label: 'Web Search' },
    { capability: 'email_send', granted: false, label: 'Send Email' },
  ];

  await page.route(`**/api/v1/bots/${botId}/identity*`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<Record<string, unknown>>(route);
      const handle = typeof body.handle === 'string' && body.handle ? body.handle : String(botState.handle);
      botState = {
        ...botState,
        handle,
        address: `@${handle}`,
        peer_card: typeof body.peer_card === 'string' ? body.peer_card : botState.peer_card,
        timezone: typeof body.timezone === 'string' ? body.timezone : botState.timezone,
      };
      return json(route, {
        bot_id: botId,
        handle: botState.handle,
        address: botState.address,
        peer_card: botState.peer_card,
        timezone: botState.timezone,
      });
    }
    return json(route, { bot_id: botId, handle: botState.handle, address: botState.address });
  });
  await page.route(`**/api/v1/bots/${botId}/owner*`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<{ owner_user_id?: string }>(route);
      if (body.owner_user_id) {
        botState = { ...botState, owner_user_id: body.owner_user_id };
      }
      return json(route, {
        bot_id: botId,
        handle: botState.handle,
        owner_user_id: botState.owner_user_id,
      });
    }
    return json(route, { bot_id: botId, owner_user_id: botState.owner_user_id });
  });
  await page.route(`**/api/v1/bots/${botId}/peer-policy*`, (route) =>
    json(route, {
      bot_id: botId,
      inbound_mode: 'approve_requests',
      max_inbound_per_hour: 20,
      grants: [],
      version: 1,
    }),
  );
  await page.route(`**/api/v1/bots/${botId}/peer-requests*`, (route) =>
    json(route, { items: [] }),
  );
  await page.route(`**/api/v1/bots/${botId}/dms*`, (route) =>
    json(route, { items: [] }),
  );
  await page.route(`**/api/v1/bots/${botId}/tasks*`, (route) =>
    json(route, {
      items: [
        {
          bot_id: botId,
          task_slug: 'weekly',
          task_name: 'Weekly Report',
          address: '@atlas/weekly',
          kind: 'routine',
          status: 'active',
        },
      ],
    }),
  );
  await page.route(`**/api/v1/bots/${botId}/instructions*`, (route) =>
    json(route, { bot_id: botId, content: 'Always summarize cleanly.', rev: 2 }),
  );
  await page.route(`**/api/v1/bots/${botId}/grants*`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<{ grants?: typeof grants; capability?: string; granted?: boolean }>(route);
      if (Array.isArray(body.grants)) {
        grants = body.grants;
      } else if (body.capability) {
        grants = grants.map((g) =>
          g.capability === body.capability ? { ...g, granted: Boolean(body.granted) } : g,
        );
      } else {
        grants = grants.map((g, i) => (i === 0 ? { ...g, granted: !g.granted } : g));
      }
      return json(route, { bot_id: botId, grants });
    }
    return json(route, { bot_id: botId, grants });
  });
  await page.route(`**/api/v1/bots/${botId}/placement*`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<{ placement?: string }>(route);
      if (body.placement) botState = { ...botState, placement: body.placement };
    }
    return json(route, botState);
  });
  await page.route(`**/api/v1/bots/${botId}/export*`, (route) =>
    json(route, { bot: botState, version: 1 }),
  );
  await page.route(`**/api/v1/bots/${botId}`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<Record<string, unknown>>(route);
      botState = {
        ...botState,
        ...body,
        ...(body.models && typeof body.models === 'object'
          ? { models: { ...(botState.models as Record<string, unknown>), ...(body.models as Record<string, unknown>) } }
          : {}),
        version: Number(botState.version ?? 1) + 1,
      };
      return json(route, botState);
    }
    return json(route, botState);
  });
  await page.route('**/api/v1/inference/models*', (route) =>
    json(route, {
      items: [
        { id: 'fake/fake-smart', provider: 'fake', display_name: 'Fake Smart', context_window: 128000, vision: true, tool_calls: true },
        { id: 'anthropic/claude-sonnet-4-5', provider: 'anthropic', display_name: 'Claude Sonnet 4.5', context_window: 200000, vision: true, tool_calls: true },
        { id: 'xai/grok-4', provider: 'xai', display_name: 'Grok 4', context_window: 131072, vision: true, tool_calls: true },
      ],
    }),
  );
  await page.route('**/api/v1/model-profiles*', (route) =>
    json(route, {
      items: [
        { id: 'prof_1', slug: 'balanced-default', name: 'Balanced Default', scope: 'account', instructions: 'Balanced', fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5', default_reasoning_effort: 'medium', is_default: true, locked_by_org: false, version: 1, created_at: NOW_ISO, updated_at: NOW_ISO },
      ],
    }),
  );
  await page.route('**/api/v1/computers*', (route) =>
    json(route, { items: [{ id: SEED_IDS.computerId, name: 'Atlas box', provider: 'docker', size: 'small', state: 'running' }] }),
  );
}

async function installS06Fixture(page: Page): Promise<void> {
  const newBotId = '01J0NEWBOT0000000000000001';
  await page.route('**/api/v1/registry/plugins*', (route) =>
    json(route, {
      items: [
        {
          name: 'work-sales-dossier',
          display_name: 'Pre-Meeting Client Dossiers',
          description: 'Automatic pre-meeting client dossiers',
          version: '1.0.0',
        },
      ],
    }),
  );
  await page.route('**/api/v1/bots/import*', (route) =>
    json(route, {
      id: '01J0NEWBOT0000000000000002',
      name: 'Imported Bot',
      default_conversation_id: SEED_IDS.conversationId,
    }, 201),
  );
  await page.route(`**/api/v1/bots/${newBotId}`, (route) =>
    json(route, {
      id: newBotId,
      name: 'Suite Bot',
      approval_mode: 'ask',
      placement: 'cloud',
      models: { main: { engine: 'anthropic', model: 'claude-sonnet-4-5' } },
      model_selection: { mode: 'cloud' },
      version: 1,
    }),
  );
  await page.route('**/api/v1/bots/*/conversations*', (route) => {
    if (route.request().method() === 'POST') {
      return json(route, { id: SEED_IDS.conversationId, bot_id: newBotId, title: 'New chat' }, 201);
    }
    return json(route, { items: [{ id: SEED_IDS.conversationId, bot_id: newBotId, title: 'New chat' }] });
  });
  await page.route(`**/api/v1/conversations/${SEED_IDS.conversationId}/messages*`, (route) =>
    json(route, { items: [] }),
  );
  await page.route('**/api/v1/bots', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ name?: string }>(route);
      return json(
        route,
        { id: newBotId, name: body.name ?? 'Suite Bot', default_conversation_id: SEED_IDS.conversationId },
        201,
      );
    }
    return route.continue();
  });
}

async function installS07Fixture(page: Page): Promise<void> {
  const compId = SEED_IDS.computerId;
  await page.routeWebSocket(`**/api/v1/computers/${compId}/screen**`, (ws) => {
    ws.send(JSON.stringify({ type: 'ready', capability: 'view', fence: 1 }));
    ws.onMessage((raw) => {
      if (typeof raw !== 'string') return;
      const msg = JSON.parse(raw) as { type?: string };
      if (msg.type === 'takeover') {
        ws.send(JSON.stringify({ type: 'takeover_ack', fence: 2 }));
      } else if (msg.type === 'handback') {
        ws.send(JSON.stringify({ type: 'handback_ack', fence: 2 }));
      }
    });
  });
  await page.route(`**/api/v1/computers/${compId}`, (route) =>
    json(route, { id: compId, name: 'Atlas box', provider: 'docker', state: 'running' }),
  );
  await page.route(`**/api/v1/computers/${compId}/restart-browser`, (route) =>
    json(route, { computer_id: compId, restarted: true, throttled: false }),
  );
  let status = 'pending';
  await page.route('**/api/v1/sign-in-requests**', (route) => {
    const url = route.request().url();
    if (url.endsWith('/take-over')) {
      status = 'taken_over';
      return json(route, {
        id: 'sir_live_1',
        computer_id: compId,
        site: 'crm.acme.test',
        status,
        handoff_mode: 'provider_live_view',
        backend_kind: 'browserbase-mcp',
        live_view_expires_at: FUTURE_ISO,
        live_view_url: '/fake/browser-mcp/live-view/lv_demo',
      });
    }
    if (url.endsWith('/finish')) {
      status = 'finished';
      return json(route, { id: 'sir_live_1', status });
    }
    if (url.endsWith('/cancel')) {
      status = 'cancelled';
      return json(route, { id: 'sir_live_1', status });
    }
    return json(route, {
      items:
        status === 'finished' || status === 'cancelled'
          ? []
          : [
              {
                id: 'sir_live_1',
                computer_id: compId,
                site: 'crm.acme.test',
                reason: 'Sign in required for CRM',
                status,
                handoff_mode: 'provider_live_view',
                backend_kind: 'browserbase-mcp',
                live_view_expires_at: FUTURE_ISO,
                ...(status === 'taken_over'
                  ? { live_view_url: '/fake/browser-mcp/live-view/lv_demo' }
                  : {}),
              },
            ],
    });
  });
}

async function installS08Fixture(page: Page): Promise<void> {
  const compId = SEED_IDS.computerId;
  const files = [
    { path: 'README.md', name: 'README.md', is_dir: false, size: 32, mode: '0644', mod_time: NOW_ISO },
  ];
  let procs = [
    { pid: 1, user: 'root', state: 'S', command: '/sbin/init' },
    { pid: 504, user: 'hugo', state: 'R', command: 'node worker.js' },
  ];

  await page.routeWebSocket(`**/api/v1/computers/${compId}/terminal**`, (ws) => {
    ws.send(JSON.stringify({ type: 'started', cols: 80, rows: 24 }));
    ws.onMessage((raw) => {
      if (typeof raw !== 'string') return;
      const msg = JSON.parse(raw) as { type?: string; data?: string };
      if (msg.type === 'input' && msg.data) {
        ws.send(JSON.stringify({ type: 'output', encoding: 'utf8', data: `out: ${msg.data}` }));
      }
    });
  });
  await page.route(`**/api/v1/computers/${compId}`, (route) =>
    json(route, { id: compId, name: 'Atlas box', state: 'running' }),
  );
  await page.route(`**/api/v1/computers/${compId}/files**`, (route) => {
    if (route.request().url().includes('/files/content')) {
      if (route.request().method() === 'PUT') {
        const body = readJsonBody<{ path: string; content: string }>(route);
        files.push({
          path: body.path || 'new.txt',
          name: body.path || 'new.txt',
          is_dir: false,
          size: (body.content || 'ok').length,
          mode: '0644',
          mod_time: NOW_ISO,
        });
        return json(route, { computer_id: compId, path: body.path || 'new.txt', bytes_written: (body.content || 'ok').length });
      }
      return json(route, {
        computer_id: compId,
        path: 'README.md',
        encoding: 'utf8',
        content: 'Welcome to Atlas companion box.\n',
        size: 32,
        eof: true,
      });
    }
    return json(route, { path: '.', items: files });
  });
  await page.route(`**/api/v1/computers/${compId}/processes**`, (route) => {
    if (route.request().method() === 'POST' && route.request().url().endsWith('/kill')) {
      procs = procs.filter((p) => p.pid !== 504);
      return json(route, { computer_id: compId, pid: 504, signal: 'TERM', killed: true });
    }
    return json(route, { items: procs });
  });
}

async function installS09Fixture(page: Page): Promise<void> {
  const botId = SEED_IDS.botId;
  const sid = 'teach_sess_001';
  const skillId = 'skill_draft_001';

  await page.route(`**/api/v1/bots/${botId}`, (route) =>
    json(route, { id: botId, name: 'atlas', approval_mode: 'ask' }),
  );
  await page.route(`**/api/v1/bots/${botId}/teach/sessions*`, (route) =>
    json(route, { id: sid, bot_id: botId, status: 'recording', started_at: NOW_ISO }, 201),
  );
  await page.route(`**/api/v1/teach/sessions/${sid}/stop*`, (route) =>
    json(route, {
      id: sid,
      status: 'draft_ready',
      draft: {
        name: 'export-weekly-csv',
        description: 'Exports the weekly CSV report',
        skill_md: '---\nname: export-weekly-csv\n---\n1. Open report\n2. Click export\n',
        replay_yaml: 'steps:\n  - click: "#export"\n',
      },
    }),
  );
  await page.route(`**/api/v1/teach/sessions/${sid}/draft*`, (route) =>
    json(route, {
      name: 'export-weekly-csv',
      description: 'Exports the weekly CSV report',
      skill_md: '---\nname: export-weekly-csv\n---\n1. Open report\n2. Click export\n',
      replay_yaml: 'steps:\n  - click: "#export"\n',
    }),
  );
  await page.route(`**/api/v1/teach/sessions/${sid}/save*`, (route) =>
    json(route, { skill: { id: skillId, name: 'export-weekly-csv', rev: 1 }, id: skillId, skill_id: skillId, name: 'export-weekly-csv', rev: 1 }, 201),
  );
  await page.route('**/api/v1/skills/*/test*', (route) =>
    json(route, { ok: true, run_id: 'run_test_001', skill_id: skillId, status: 'passed', summary: 'Dry run passed' }),
  );
}

async function installS10Fixture(page: Page): Promise<void> {
  const peerRequestId = '01J0SEED000000000000PRQ001';
  let peerResolved = false;

  await page.route('**/api/v1/bots*', (route) =>
    json(route, {
      items: [
        { id: SEED_IDS.botId, name: 'atlas', handle: 'atlas', address: '@atlas' },
        { id: BOT_SCOUT_ID, name: 'scout', handle: 'scout', address: '@scout' },
      ],
    }),
  );
  await page.route('**/api/v1/bots/*/peer-requests*', (route) => {
    const url = route.request().url();
    if (!peerResolved && url.includes(`/bots/${SEED_IDS.botId}/peer-requests`)) {
      return json(route, {
        items: [
          {
            id: peerRequestId,
            dm_id: SEED_IDS.dmId,
            from_address: '@scout',
            to_address: '@atlas',
            to_bot_id: SEED_IDS.botId,
            channel: 'dm',
            preview: 'Can I hand off this ticket?',
            status: 'pending',
          },
        ],
      });
    }
    return json(route, { items: [] });
  });
  await page.route('**/api/v1/peer-requests/*/decision*', (route) => {
    const body = readJsonBody<{ decision?: string }>(route);
    peerResolved = true;
    return json(route, {
      id: peerRequestId,
      dm_id: SEED_IDS.dmId,
      from_address: '@scout',
      to_bot_id: SEED_IDS.botId,
      channel: 'dm',
      status: body.decision === 'deny' || body.decision === 'block' ? 'denied' : 'approved',
      decision: body.decision ?? 'allow_once',
    });
  });
  await page.route('**/api/v1/approvals**', (route) => {
    if (route.request().method() === 'POST') {
      return json(route, { status: 'answered', answer: 'allow_once' });
    }
    return json(route, {
      items: [
        {
          id: SEED_IDS.approvalId,
          kind: 'send',
          summary: 'Send Q3 summary email',
          status: 'open',
          action_fingerprint: 'fp_send_q3',
          detail: { bot_id: SEED_IDS.botId, conversation_id: SEED_IDS.conversationId, tool: 'email__send' },
        },
        {
          id: '01J0SEED000000000000APR002',
          kind: 'send',
          summary: 'Send Q3 summary email',
          status: 'open',
          action_fingerprint: 'fp_send_q3',
          detail: { bot_id: SEED_IDS.botId, conversation_id: SEED_IDS.conversationId, tool: 'email__send' },
        },
      ],
    });
  });
}

async function installS11Fixture(page: Page): Promise<void> {
  const rtnId = SEED_IDS.routineId;
  let enabled = true;
  let runs: Array<Record<string, unknown>> = [
    {
      id: '01J0SEED000000000000RRN001',
      fire_id: SEED_IDS.fireId,
      routine_id: rtnId,
      status: 'done',
      started_at: NOW_ISO,
      finished_at: NOW_ISO,
      briefing_url: '/api/v1/routines/briefings/run_rtn_1',
      briefing_summary: 'All 3 checks passed.',
    },
  ];
  const makeRoutine = () => ({
    id: rtnId,
    bot_id: SEED_IDS.botId,
    name: 'Morning Briefing',
    instruction: 'Summarize daily KPIs',
    enabled,
    status: enabled ? 'active' : 'paused',
    paused: !enabled,
    workflow_mode: 'dag',
    steps: [
      { id: 'step_1', name: 'Collect KPIs', bot_id: SEED_IDS.botId, instruction: 'Gather daily metrics', depends_on: [] },
    ],
    webhook_url: 'https://hugo.localtest.me/api/v1/hooks/rtn1',
    webhook_token_id: 'wht_1',
    next_fires: ['2026-12-14T08:00:00Z', '2026-12-15T08:00:00Z', '2026-12-16T08:00:00Z'],
    triggers: [
      { id: 'trg_1', kind: 'schedule', cron: '0 8 * * 1-5', timezone: 'UTC' },
      { id: 'trg_2', kind: 'webhook', url: 'https://hugo.localtest.me/api/v1/hooks/rtn1' },
    ],
    version: 1,
    runs,
  });

  await page.route('**/api/v1/bots/*/routines**', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<Record<string, unknown>>(route);
      return json(route, { ...makeRoutine(), ...body, id: 'rtn_new_1' }, 201);
    }
    return json(route, { items: [makeRoutine()] });
  });
  await page.route('**/api/v1/bots', (route) =>
    json(route, { items: [{ id: SEED_IDS.botId, name: 'atlas', status: 'online' }] }),
  );
  await page.route('**/api/v1/routines/**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/webhook:rotate') || url.includes('/webhook')) {
      if (method === 'POST') {
        return json(route, {
          routine_id: rtnId,
          webhook_url: 'https://hugo.localtest.me/api/v1/hooks/rtn1',
          secret: 'whsec_suite_rotated_once_001',
          webhook_secret: 'whsec_suite_rotated_once_001',
        });
      }
      return json(route, { routine_id: rtnId, webhook_url: 'https://hugo.localtest.me/api/v1/hooks/rtn1' });
    }
    if (url.endsWith('/run')) {
      const next = { id: `run_rtn_${runs.length + 1}`, routine_id: rtnId, status: 'running', started_at: NOW_ISO };
      runs = [next, ...runs];
      return json(route, next, 201);
    }
    if (url.includes('/runs') && url.includes('/steps')) {
      return json(route, {
        routine_id: rtnId,
        fire_id: SEED_IDS.fireId,
        workflow_mode: 'dag',
        briefing_template: 'morning-executive-v1',
        briefing_url: '/api/v1/artifacts/briefing-001.md',
        items: [
          {
            id: 'srun_1',
            routine_run_id: '01J0SEED000000000000RRN001',
            step_id: 'step_1',
            step_key: 'kpis',
            title: 'Collect KPIs',
            bot_id: SEED_IDS.botId,
            status: 'done',
            attempt: 1,
            wave: 0,
            output_summary: 'All 3 checks passed.',
            started_at: NOW_ISO,
            finished_at: NOW_ISO,
          },
        ],
      });
    }
    if (url.includes('/runs/') && url.endsWith('/output')) {
      return json(route, {
        routine_id: rtnId,
        fire_id: SEED_IDS.fireId,
        run_id: SEED_IDS.runId,
        sentinel: 'none',
        summary: 'Generated daily KPI summary cleanly.',
        delivered_to: [{ kind: 'board', id: SEED_IDS.boardId }],
        attachments: [],
      });
    }
    if (url.includes('/attachments')) {
      return json(route, { items: [] });
    }
    if (url.includes('/runs')) {
      return json(route, { items: runs });
    }
    if (method === 'PATCH' || method === 'PUT') {
      const body = readJsonBody<{ enabled?: boolean; paused?: boolean; status?: string }>(route);
      if (typeof body.enabled === 'boolean') enabled = body.enabled;
      else if (typeof body.paused === 'boolean') enabled = !body.paused;
      else if (body.status) enabled = body.status !== 'paused';
      else enabled = !enabled;
      return json(route, makeRoutine());
    }
    return json(route, makeRoutine());
  });
  await page.route(`**/api/v1/runs/${SEED_IDS.runId}**`, (route) => {
    const url = route.request().url();
    if (url.includes('/transfers')) return json(route, { items: [] });
    if (url.includes('/attachments')) return json(route, { items: [] });
    return json(route, { id: SEED_IDS.runId, bot_id: SEED_IDS.botId, status: 'completed' });
  });
}

async function installS12Fixture(page: Page): Promise<void> {
  const skillId = '01J0SEED000000000000SKL001';
  const files = [
    { path: 'SKILL.md', size: 64, sha256: 'aaa111', is_script: false, approved: true },
    { path: 'scripts/check.sh', size: 42, sha256: 'bbb222', is_script: true, approved: false },
    { path: 'references/guide.md', size: 28, sha256: 'ccc333', is_script: false, approved: true },
  ];
  await page.route('**/api/v1/bots/*/skills/*', (route) =>
    json(route, { skill_id: skillId, bot_id: SEED_IDS.botId, attached: true }),
  );
  await page.route('**/api/v1/bots', (route) =>
    json(route, { items: [{ id: SEED_IDS.botId, name: 'atlas' }] }),
  );
  await page.route('**/api/v1/skills**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/import')) {
      return json(route, {
        preview: { name: 'imported-skill', files: ['SKILL.md'], digest: 'sha256:imp001' },
        skill: { id: 'skill_imp_1', name: 'imported-skill', rev: 1 },
      });
    }
    if (url.includes('/rollback')) {
      return json(route, { id: skillId, name: 'weekly-digest', rev: 3, active_rev: 1 });
    }
    if (url.includes('/scripts/approvals')) {
      if (isWriteMethod(route)) {
        return json(route, { id: 'appr_1', path: 'scripts/check.sh', sha256: 'bbb222', approved: true }, 201);
      }
      return json(route, { items: [] });
    }
    if (url.includes('/files/content')) {
      if (method === 'PUT' || method === 'POST') {
        return json(route, { path: 'references/notes.md', size: 12, rev: 3 }, 201);
      }
      if (method === 'DELETE') {
        return json(route, { deleted: true, rev: 3 });
      }
      return json(route, { path: 'references/guide.md', encoding: 'utf8', content: '# Guide\n' });
    }
    if (url.includes('/files')) {
      if (method === 'DELETE') return json(route, { deleted: true, rev: 3 });
      if (method === 'PUT' || method === 'POST') return json(route, { path: 'references/notes.md', size: 12, rev: 3 }, 201);
      return json(route, { items: files });
    }
    if (url.includes('/revisions')) {
      return json(route, {
        items: [
          { rev: 2, revision: 2, digest: 'sha256:r2', created_at: NOW_ISO, summary: 'Added script' },
          { rev: 1, revision: 1, digest: 'sha256:r1', created_at: NOW_ISO, summary: 'Initial' },
        ],
      });
    }
    if (isWriteMethod(route)) {
      return json(route, { id: skillId, name: 'weekly-digest', rev: 3, skill_md: '---\nname: weekly-digest\n---\nUpdated.' }, 201);
    }
    if (url.endsWith(`/${skillId}`)) {
      return json(route, {
        id: skillId,
        name: 'weekly-digest',
        summary: 'Compiles weekly digest',
        source: 'authored',
        rev: 2,
        skill_md: '---\nname: weekly-digest\n---\nCompile weekly digest.',
        bot_ids: [SEED_IDS.botId],
        files,
      });
    }
    return json(route, {
      items: [
        {
          id: skillId,
          name: 'weekly-digest',
          summary: 'Compiles weekly digest',
          source: 'authored',
          rev: 2,
          skill_md: '---\nname: weekly-digest\n---\nCompile weekly digest.',
          bot_ids: [SEED_IDS.botId],
          files,
        },
      ],
    });
  });
}

async function installS13Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/registry/plugins*', (route) =>
    json(route, {
      items: [
        {
          name: 'acme/slack-digest',
          version: '1.2.0',
          latest_version: '1.2.0',
          digest: 'sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef',
          summary: 'Slack daily digest plugin',
          description: 'Slack daily digest plugin',
          verified: true,
          listing: 'public',
          permissions: ['messages:read', 'channels:read'],
          signature: 'sig_ok_120',
          publisher: 'acme',
        },
      ],
    }),
  );
  await page.route('**/api/v1/plugins**', (route) => {
    const method = route.request().method();
    if (method === 'POST' || method === 'PUT') {
      return json(route, { name: 'acme/slack-digest', version: '1.2.0', status: 'installed', signature_ok: true }, 201);
    }
    if (method === 'DELETE') {
      return json(route, { removed: true });
    }
    return json(route, {
      items: [
        {
          name: 'acme/github-ops',
          version: '1.0.0',
          latest_version: '1.1.0',
          digest: 'sha256:abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890',
          update_available: true,
          permissions: ['repo:read'],
          latest_permissions: ['repo:read', 'issues:write'],
          signature_ok: true,
        },
      ],
    });
  });
}

async function installS14Fixture(page: Page): Promise<void> {
  const srvId = 'mcp_srv_001';
  let enabled = true;
  let tools = [
    { name: 'list_issues', description: 'List issues', policy: 'allow', read_only: true },
    { name: 'create_issue', description: 'Create issue', policy: 'ask', destructive: true },
  ];

  await page.route('**/api/v1/mcp/parse*', (route) =>
    json(route, {
      kind: 'json',
      drafts: [
        {
          name: 'linear-mcp',
          transport: 'streamable-http',
          url: 'https://mcp.linear.app/sse',
          runs_on: 'cloud',
          missing_fields: [],
          warnings: [],
        },
      ],
    }),
  );
  await page.route('**/api/v1/mcp/servers**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/tools/') && url.endsWith('/policy')) {
      const body = readJsonBody<{ policy?: string }>(route);
      tools = tools.map((t, i) => (i === 0 ? { ...t, policy: body.policy ?? 'ask' } : t));
      return json(route, tools[0]);
    }
    if (url.endsWith('/tools')) {
      return json(route, { items: tools });
    }
    if (url.endsWith('/test')) {
      return json(route, { server_id: srvId, ok: true, tools_count: tools.length, message: 'Connected: 2 tools' });
    }
    if (url.includes('/oauth/start')) {
      return json(route, {
        server_id: srvId,
        authorization_url: 'https://hugo.localtest.me/fake/idp/authorize?mcp=1',
        state: 'st_mcp_1',
        redirect_uri: 'https://hugo.localtest.me/api/v1/mcp/oauth/callback',
        callback_mode: 'cloud',
        expires_at: FUTURE_ISO,
      });
    }
    if (method === 'PATCH' || method === 'PUT') {
      const body = readJsonBody<{ enabled?: boolean }>(route);
      enabled = typeof body.enabled === 'boolean' ? body.enabled : !enabled;
      return json(route, { id: srvId, name: 'Linear MCP', transport: 'streamable-http', url: 'https://mcp.linear.app/sse', runs_on: 'cloud', enabled, health: 'healthy', version: 2 });
    }
    if (method === 'POST') {
      return json(route, { id: 'mcp_srv_new', name: 'Linear MCP', transport: 'streamable-http', url: 'https://mcp.linear.app/sse', runs_on: 'cloud', enabled: true, health: 'healthy', version: 1 }, 201);
    }
    return json(route, {
      items: [
        {
          id: srvId,
          name: 'Linear MCP',
          url: 'https://mcp.linear.app/sse',
          transport: 'streamable-http',
          runs_on: 'cloud',
          enabled,
          health: 'healthy',
          version: 1,
        },
      ],
    });
  });
  await page.route('**/api/v1/integrations/domain-policies**', (route) => {
    if (isWriteMethod(route)) {
      return json(route, { id: 'pol_1', domain: 'linear.app', routing_mode: 'force_browser', updated_at: NOW_ISO }, 201);
    }
    return json(route, { items: [] });
  });
}

async function installS15Fixture(page: Page, testid: string): Promise<void> {
  await page.route('**/api/v1/entitlements*', (route) =>
    json(route, {
      plan_id: 'pro',
      limits: {
        max_companions: testid === 'companion-limit' ? 1 : 5,
        allowed_providers: ['docker', 'fly', 'e2b'],
        allowed_sizes: ['small', 'medium'],
      },
      usage: { companions: 1 },
    }),
  );
  await page.route('**/api/v1/computers**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/wake')) return json(route, { id: SEED_IDS.computerId, state: 'running' });
    if (url.endsWith('/sleep')) return json(route, { id: SEED_IDS.computerId, state: 'stopped' });
    if (method === 'DELETE') return json(route, { deleted: true });
    if (method === 'POST') {
      if (testid === 'companion-limit') {
        return json(
          route,
          {
            code: 'companion_limit',
            title: 'Companion limit reached',
            detail: 'Your plan allows up to 1 companion.',
            upgrade_url: '/portal/plan',
          },
          402,
        );
      }
      return json(route, { id: 'comp_new_1', name: 'Suite Box', provider: 'fly', size: 'small', state: 'creating' }, 201);
    }
    return json(route, {
      items: [
        { id: SEED_IDS.computerId, name: 'Atlas box', provider: 'docker', size: 'small', role: 'primary', state: 'running' },
        { id: '01J0SEED000000000000CMP002', name: 'Research box', provider: 'fly', size: 'medium', role: 'additional', state: 'stopped' },
      ],
    });
  });
}

async function installS16Fixture(page: Page): Promise<void> {
  let devices = [
    {
      id: SEED_IDS.deviceId,
      name: 'MacBook Pro',
      kind: 'desktop',
      status: 'linked',
      revoked_at: null as string | null,
      last_seen_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/devices**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/link/approve')) {
      const created = { id: 'dev_linked_2', name: 'Suite Laptop', kind: 'desktop', status: 'linked', revoked_at: null, last_seen_at: NOW_ISO };
      devices = [...devices, created];
      return json(route, created, 200);
    }
    if (url.includes('/revoke') || method === 'DELETE') {
      devices = devices.map((d) => ({ ...d, status: 'revoked', revoked_at: NOW_ISO }));
      return json(route, { id: SEED_IDS.deviceId, status: 'revoked', revoked_at: NOW_ISO });
    }
    return json(route, { items: devices });
  });
  await page.route('**/api/v1/auth/reauth/requests**', (route) => json(route, { items: [] }));
}

async function installS17Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/inference/models*', (route) =>
    json(route, {
      items: [
        {
          id: 'anthropic/claude-sonnet-4-5',
          provider: 'anthropic',
          display_name: 'Claude Sonnet 4.5',
          context_window: 200000,
          vision: true,
          tool_calls: true,
          structured_outputs: true,
          reasoning_effort: true,
          input_per_mtok_micros: 3_000_000,
          output_per_mtok_micros: 15_000_000,
          cost_tier: 'standard',
        },
        {
          id: 'xai/grok-4',
          provider: 'xai',
          display_name: 'Grok 4',
          context_window: 131072,
          vision: true,
          tool_calls: true,
          structured_outputs: true,
          reasoning_effort: true,
          input_per_mtok_micros: 3_000_000,
          output_per_mtok_micros: 15_000_000,
          cost_tier: 'standard',
        },
        {
          id: 'google/gemini-2.5-pro',
          provider: 'google',
          display_name: 'Gemini 2.5 Pro',
          context_window: 1000000,
          vision: true,
          tool_calls: true,
          structured_outputs: true,
          reasoning_effort: true,
          input_per_mtok_micros: 1_250_000,
          output_per_mtok_micros: 10_000_000,
          cost_tier: 'standard',
        },
      ],
    }),
  );
  await page.route('**/api/v1/billing/balance*', (route) =>
    json(route, { balance_micros: 42_500_000, available_micros: 42_500_000, balance_usd: 42.5, currency: 'USD' }),
  );
  await page.route('**/api/v1/credentials**', (route) => {
    if (isWriteMethod(route)) {
      return json(route, {
        id: 'cred_eng_1',
        scope: 'account',
        name: 'engine:xai',
        kind: 'api_token',
        site_patterns: [],
        key_version: 'v1',
        allowed_tools: [],
        allowed_bot_ids: [],
        created_by: 'usr_1',
        version: 1,
        created_at: NOW_ISO,
      }, 201);
    }
    return json(route, {
      items: [
        {
          id: 'cred_eng_g',
          scope: 'account',
          name: 'engine:google',
          kind: 'api_token',
          site_patterns: [],
          key_version: 'v1',
          allowed_tools: [],
          allowed_bot_ids: [],
          created_by: 'usr_1',
          version: 1,
          created_at: NOW_ISO,
        },
      ],
    });
  });
  let keys: Array<Record<string, unknown>> = [
    { id: 'key_001', name: 'ci-runner', prefix: 'hg_live_abc', scopes: ['bots:read', 'chat:write'], status: 'active', created_at: NOW_ISO },
  ];
  await page.route('**/api/v1/api-keys**', (route) => {
    const method = route.request().method();
    if (method === 'POST') {
      const created = {
        id: 'key_002',
        name: 'suite-key',
        prefix: 'hg_live_xyz',
        scopes: ['bots:read', 'chat:write'],
        secret: 'hg_live_xyz_once_only',
        key: 'hg_live_xyz_once_only',
        status: 'active',
        created_at: NOW_ISO,
      };
      keys = [created, ...keys];
      return json(route, created, 201);
    }
    if (method === 'DELETE' || route.request().url().includes('/revoke')) {
      keys = keys.map((k) => ({ ...k, status: 'revoked', revoked_at: NOW_ISO }));
      return json(route, { id: 'key_001', status: 'revoked', revoked_at: NOW_ISO });
    }
    return json(route, { items: keys });
  });
}

async function installS18Fixture(page: Page): Promise<void> {
  const botId = SEED_IDS.botId;
  let memoryOn = true;
  let content = 'Seeded Atlas memory.';
  let rev = 2;

  await page.route(`**/api/v1/bots/${botId}/memory**`, (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/memory/journal')) {
      return json(route, {
        items: [
          {
            id: 'jrn_2',
            bot_id: botId,
            path: 'MEMORY.md',
            before: 'Previous memory content.',
            after: content,
            run_id: 'run_1',
            actor: 'bot:atlas',
            created_at: NOW_ISO,
          },
        ],
      });
    }
    if (url.includes('/memory/file')) {
      if (method === 'PUT' || method === 'POST') {
        const body = readJsonBody<{ content?: string }>(route);
        content = body.content ?? 'Updated memory content.';
        rev += 1;
        return json(route, { bot_id: botId, path: 'MEMORY.md', content, rev, updated_at: FUTURE_ISO });
      }
      return json(route, { bot_id: botId, path: 'MEMORY.md', content, rev, updated_at: NOW_ISO });
    }
    if (url.includes('/undo')) {
      content = 'Previous memory content.';
      rev += 1;
      return json(route, { bot_id: botId, path: 'MEMORY.md', content, rev, updated_at: FUTURE_ISO });
    }
    return json(route, {
      items: [{ path: 'MEMORY.md', content, rev, updated_at: NOW_ISO }],
    });
  });
  await page.route(`**/api/v1/bots/${botId}`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<{ memory_on?: boolean; memory_enabled?: boolean }>(route);
      if (typeof body.memory_on === 'boolean') memoryOn = body.memory_on;
      else if (typeof body.memory_enabled === 'boolean') memoryOn = body.memory_enabled;
      else memoryOn = !memoryOn;
    }
    return json(route, { id: botId, name: 'atlas', memory_on: memoryOn, memory_enabled: memoryOn, version: 1 });
  });
  await page.route('**/api/v1/knowledge*', (route) => json(route, { items: [] }));
  await page.route('**/api/v1/memory/shared*', (route) => json(route, { items: [] }));
}

async function installS19Fixture(page: Page): Promise<void> {
  const chId = SEED_IDS.channelId;
  const convId = SEED_IDS.conversationId;
  let channel: Record<string, unknown> = {
    id: chId,
    name: 'ops',
    instructions: 'Daily operations channel.',
    routing: 'lead',
    lead_bot_id: SEED_IDS.botId,
    version: 1,
    conversation_id: convId,
    members: [
      { member_kind: 'bot', member_id: SEED_IDS.botId },
      { member_kind: 'bot', member_id: BOT_SCOUT_ID },
      { member_kind: 'bot', member_id: BOT_LEDGER_ID },
    ],
  };
  const msgs: Array<Record<string, unknown>> = [
    { id: 'cmsg_1', bot_id: SEED_IDS.botId, kind: 'assistant', title: 'Welcome to #ops.', created_at: NOW_ISO },
  ];

  await page.route(`**/api/v1/conversations/${convId}/messages*`, (route) =>
    json(route, { items: msgs }),
  );
  await page.route(`**/api/v1/channels/${chId}/messages*`, (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ body?: string; text?: string }>(route);
      const text = body.text ?? body.body ?? '@atlas suite check';
      msgs.push({ id: `cmsg_${msgs.length + 1}`, kind: 'user', title: text, created_at: NOW_ISO });
      return json(route, { ...channel, message_id: `cmsg_${msgs.length}`, run_id: 'run_ops_2' });
    }
    return json(route, { items: msgs });
  });
  await page.route(`**/api/v1/channels/${chId}/members*`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<{ members?: unknown[] }>(route);
      if (Array.isArray(body.members)) {
        channel = { ...channel, members: body.members, version: Number(channel.version) + 1 };
      }
      return json(route, channel);
    }
    return json(route, channel);
  });
  await page.route(`**/api/v1/channels/${chId}`, (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<Record<string, unknown>>(route);
      channel = { ...channel, ...body, version: Number(channel.version) + 1 };
      return json(route, channel);
    }
    return json(route, channel);
  });
  await page.route('**/api/v1/channels', (route) => json(route, { items: [channel] }));
  await page.route('**/api/v1/bots', (route) =>
    json(route, {
      items: [
        { id: SEED_IDS.botId, name: 'atlas' },
        { id: BOT_SCOUT_ID, name: 'scout' },
        { id: BOT_LEDGER_ID, name: 'ledger' },
      ],
    }),
  );
}

async function installS20Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/platform/audit**', (route) => {
    if (route.request().url().includes('format=csv')) {
      return route.fulfill({ status: 200, contentType: 'text/csv', body: 'id,actor,action\nplat_1,operator@hugo.test,platform.org.updated\n' });
    }
    return json(route, {
      items: [
        { id: 'plat_1', actor: 'operator@hugo.test', action: 'platform.org.updated', resource_type: 'account', outcome: 'allow', at: NOW_ISO, created_at: NOW_ISO },
      ],
    });
  });
  await page.route('**/api/v1/audit**', (route) => {
    if (route.request().url().includes('format=csv') || route.request().url().includes('/export')) {
      return route.fulfill({ status: 200, contentType: 'text/csv', body: 'id,actor,action\naud_1,owner@acme.test,bot.create\n' });
    }
    return json(route, {
      items: [
        { id: 'aud_1', actor: 'owner@acme.test', action: 'bot.create', kind: 'write', decision: 'allow', outcome: 'ok', at: NOW_ISO, created_at: NOW_ISO },
      ],
    });
  });
}

async function installS21Fixture(page: Page, testid: string): Promise<void> {
  if (testid === 'ui-version-update') {
    await page.route('**/api/v1/healthz*', (route) =>
      json(
        route,
        {
          status: 'ok',
          service: 'hugo-cloud',
          mode: 'detail',
          checkedAt: NOW_ISO,
          version: '9.9.9.999.deadbeef0',
          baseVersion: '9.9.9',
          build: '999',
          hash: 'deadbeef0',
          shortHash: 'deadbeef0',
          buildDate: NOW_ISO,
          allUp: true,
          allVersionMatch: false,
          totalServices: 1,
          upServices: 1,
          matchedServices: 0,
          services: [
            {
              service: 'hugo-cloud',
              program: 'Cloud',
              module: 'API',
              kind: 'gateway',
              status: 'ok',
              version: '9.9.9.999.deadbeef0',
              baseVersion: '9.9.9',
              build: '999',
              hash: 'deadbeef0',
              shortHash: 'deadbeef0',
              buildDate: NOW_ISO,
              go: 'go1.26.12',
              uptimeSec: '1200',
              latencyMs: 5,
              versionMatch: false,
            },
          ],
          runnerd: [],
        },
        200,
        { 'X-Hugo-Version': '9.9.9.999.deadbeef0', 'X-Hugo-Commit': 'deadbeef0' },
      ),
    );
  }
}

async function installS22Fixture(page: Page): Promise<void> {
  let pushId: string | null = 'ptok_001';
  await page.route('**/api/v1/push/tokens**', (route) => {
    if (route.request().method() === 'POST') {
      pushId = 'ptok_001';
      return json(route, { id: pushId, platform: 'web', token: 'web-tok-1' }, 201);
    }
    if (route.request().method() === 'DELETE') {
      pushId = null;
      return json(route, { deleted: true });
    }
    return json(route, { items: pushId ? [{ id: pushId, platform: 'web' }] : [] });
  });
  await page.route('**/api/v1/notifications/endpoints*', (route) =>
    json(route, {
      items: pushId ? [{ id: pushId, endpoint_kind: 'web', push_registered: true, push_token_id: pushId, enabled: true }] : [],
    }),
  );
  await page.route('**/api/v1/storage/summary*', (route) =>
    json(route, { device_id: SEED_IDS.deviceId, default_tier: 'cloud', cache_cap_bytes: 8_000_000_000, total_bytes: 1_000_000, local_cache_bytes: 1_000_000, pinned_bytes: 0, evictable_bytes: 1_000_000, protect_auth_profiles: true, categories: [] }),
  );
  await page.route('**/api/v1/mfa/site-policies*', (route) => json(route, { items: [] }));
}

async function installS23Fixture(page: Page): Promise<void> {
  const tokens = {
    input_tokens: 15_000,
    uncached_input_tokens: 5_000,
    cache_read_tokens: 8_000,
    cache_write_tokens: 2_000,
    output_tokens: 3_000,
    reasoning_tokens: 1_200,
    total_tokens: 19_200,
  };
  await page.route('**/api/v1/billing/balance*', (route) =>
    json(route, {
      balance_micros: 50_000_000,
      reserved_micros: 0,
      available_micros: 50_000_000,
      currency: 'USD',
      monthly_cloud_spend_micros: 12_500_000,
      monthly_limit_micros: 500_000_000,
      alert_threshold_pct: 80,
      hard_stop_enabled: false,
    }),
  );
  await page.route('**/api/v1/billing/usage**', (route) => {
    const url = route.request().url();
    if (url.includes('/usage/summary')) {
      return json(route, {
        group_by: 'model',
        total_events: 2,
        total_tokens: tokens,
        total_provider_cost_micros: 100_000,
        total_markup_micros: 15_000,
        total_billed_micros: 115_000,
        total_estimated_provider_micros: 100_000,
        cloud_billed_micros: 12_500_000,
        byok_estimated_micros: 75_000,
        local_events: 1,
        groups: [
          {
            key: 'claude-sonnet-4-5',
            hosted_by: 'hugo_cloud',
            billing_mode: 'hugo_cloud',
            event_count: 2,
            tokens,
            provider_cost_micros: 100_000,
            markup_micros: 15_000,
            billed_cost_micros: 115_000,
            estimated_provider_cost_micros: 100_000,
          },
        ],
      });
    }
    if (url.includes('/usage/export')) {
      return route.fulfill({
        status: 200,
        contentType: 'text/csv',
        body: 'id,at,hosted_by,model,total_tokens,billed_cost_micros\n01J0U1,2026-12-13T12:00:00Z,hugo_cloud,claude-sonnet-4-5,19200,115000\n',
      });
    }
    return json(route, {
      items: [
        {
          id: '01J00000000000000000000U01',
          at: NOW_ISO,
          hosted_by: 'hugo_cloud',
          billing_mode: 'hugo_cloud',
          call_kind: 'turn',
          model: 'claude-sonnet-4-5',
          provider: 'anthropic',
          tokens,
          provider_cost_micros: 100_000,
          markup_micros: 15_000,
          billed_cost_micros: 115_000,
          estimated_provider_cost_micros: 100_000,
        },
      ],
    });
  });
  await page.route('**/api/v1/billing/invoices*', (route) =>
    json(route, {
      items: [
        {
          id: '01J000000000000000000INV01',
          period_start: '2026-11-01T00:00:00Z',
          period_end: '2026-12-01T00:00:00Z',
          total_micros: 25_000_000,
          provider_ref: 'in_stripe_001',
          status: 'paid',
        },
      ],
    }),
  );
  await page.route('**/api/v1/billing/checkout*', (route) =>
    json(route, {
      id: 'cs_suite_1',
      url: 'https://hugo.localtest.me/fake/checkout/cs_suite_1',
      amount_micros: 25_000_000,
      currency: 'usd',
      status: 'open',
    }),
  );
  let budget = {
    id: '01J00000000000000000000BG1',
    monthly_limit_micros: 500_000_000,
    alert_threshold_pct: 80,
    hard_stop_enabled: false,
    version: 3,
    updated_at: NOW_ISO,
    created_at: NOW_ISO,
  };
  await page.route('**/api/v1/billing/budget*', (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<Record<string, unknown>>(route);
      budget = {
        ...budget,
        monthly_limit_micros:
          typeof body.monthly_limit_micros === 'number'
            ? body.monthly_limit_micros
            : budget.monthly_limit_micros,
        alert_threshold_pct:
          typeof body.alert_threshold_pct === 'number'
            ? body.alert_threshold_pct
            : budget.alert_threshold_pct,
        hard_stop_enabled:
          typeof body.hard_stop_enabled === 'boolean'
            ? body.hard_stop_enabled
            : budget.hard_stop_enabled,
        version: budget.version + 1,
        updated_at: FUTURE_ISO,
      };
      return json(route, budget);
    }
    return json(route, {
      period: '2026-12',
      monthly_cloud_spend_micros: 12_500_000,
      budget,
      items: [],
    });
  });
  await page.route('**/api/v1/billing/price-list*', (route) => json(route, { items: [] }));
}

async function installS24Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/entitlements*', (route) =>
    json(route, {
      account_id: ACME_ACCOUNT_ID,
      plan_id: 'pro',
      plan_name: 'Pro',
      limits: {
        max_bots: 10,
        max_companions: 5,
        max_always_on: 2,
        allowed_sizes: ['small', 'standard', 'large'],
        allowed_providers: ['docker', 'e2b', 'fly'],
        computer_hours_per_mo: 100,
        max_routines_per_bot: 50,
        inference_credit_usd: 50,
      },
      plan_defaults: {
        max_bots: 10,
        max_companions: 3,
        max_always_on: 1,
        allowed_sizes: ['small', 'standard'],
        allowed_providers: ['docker', 'e2b'],
        computer_hours_per_mo: 50,
        max_routines_per_bot: 50,
        inference_credit_usd: 50,
      },
      usage: {
        bots: 4,
        companions: 2,
        managed_companions: 1,
        own_provider_companions: 1,
        local_docker_computers: 1,
        always_on: 1,
        computer_hours_used: 12.5,
        routines_max_per_bot: 4,
        inference_credit_used_usd: 8.25,
      },
      overrides: [],
      member_allocations: [],
    }),
  );
  await page.route('**/api/v1/billing/checkout*', (route) =>
    json(route, {
      id: 'cs_upgrade_1',
      url: 'https://hugo.localtest.me/fake/checkout/cs_upgrade_1',
      amount_micros: 49_000_000,
      currency: 'usd',
      status: 'open',
    }),
  );
}

async function installS25Fixture(page: Page): Promise<void> {
  let members = [
    {
      id: '01J00000000000000000ACME01',
      user_id: '01J00000000000000000ACME01',
      email: 'owner@acme.test',
      display_name: 'Acme Owner',
      role: 'owner',
      status: 'active',
      auth_type: 'oidc',
    },
    {
      id: '01J00000000000000000ACME03',
      user_id: '01J00000000000000000ACME03',
      email: 'member@acme.test',
      display_name: 'Acme Member',
      role: 'member',
      status: 'active',
      auth_type: 'oidc',
    },
  ];
  await page.route('**/api/v1/accounts/*/members**', (route) => {
    const method = route.request().method();
    if (method === 'POST') {
      const body = readJsonBody<{ email?: string; role?: string; display_name?: string }>(route);
      const created = {
        id: '01J00000000000000000NEW001',
        user_id: '01J00000000000000000NEW001',
        email: body.email ?? 'invitee@acme.test',
        display_name: body.display_name ?? body.email ?? 'Invitee',
        role: body.role ?? 'member',
        status: 'invited',
        auth_type: 'oidc',
      };
      members = [...members, created];
      return json(route, created, 200);
    }
    if (method === 'PATCH' || method === 'PUT') {
      const body = readJsonBody<{ role?: string }>(route);
      members = members.map((m) =>
        m.user_id === '01J00000000000000000ACME03' ? { ...m, role: body.role ?? 'admin' } : m,
      );
      return json(route, members[1]);
    }
    if (method === 'DELETE') {
      members = members.filter((m) => m.user_id !== '01J00000000000000000ACME03');
      return json(route, { removed: true });
    }
    return json(route, { items: members });
  });
  await page.route('**/api/v1/accounts/*', (route) => {
    if (route.request().method() === 'PATCH') {
      const body = readJsonBody<Record<string, unknown>>(route);
      return json(route, {
        id: '01J0000000000000000000ACME',
        slug: String(body.slug ?? 'acme'),
        name: String(body.name ?? 'Acme Corp'),
        kind: 'org',
      });
    }
    return route.fallback();
  });
}

async function installS26Fixture(page: Page): Promise<void> {
  const providers = [
    {
      id: '01J0OIDC000000000000000001',
      idp: 'fake',
      issuer: 'https://hugo.localtest.me/fake/idp',
      client_id: 'hugo-web',
      enabled: true,
    },
  ];
  await page.route('**/api/v1/oidc-providers**', (route) => {
    const url = route.request().url();
    if (url.includes(':test') || url.includes('/test') || url.includes('/probe')) {
      return json(route, {
        id: '01J0OIDC000000000000000001',
        idp: 'fake',
        issuer: 'https://hugo.localtest.me/fake/idp',
        reachable: true,
        discovery_reachable: true,
        jwks_reachable: true,
        latency_ms: 18,
      });
    }
    if (isWriteMethod(route)) {
      const created = { id: '01J0OIDC000000000000000002', idp: 'okta-test', issuer: 'https://okta.acme.test', client_id: 'cid-1', enabled: true };
      providers.push(created);
      return json(route, created, 201);
    }
    return json(route, { items: providers });
  });
}

async function installS27Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/policies**', (route) => {
    if (route.request().url().includes('/test')) {
      return json(route, { decision: 'ask', matched_rule: 'rule-send-email' });
    }
    if (isWriteMethod(route)) {
      return json(route, { version: 2, rules: [{ id: 'rule-send-email', scope: 'org', when: 'action.kind == "send"', then: 'ask', reason: 'Suite rule' }] });
    }
    return json(route, {
      version: 1,
      rules: [{ id: 'rule-send-email', scope: 'org', when: 'action.kind == "send"', then: 'ask', reason: 'Require approval' }],
    });
  });
}

async function installS28Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/registry/plugins**', (route) => {
    const url = route.request().url();
    if (url.includes('/revoke')) return json(route, { version: '1.0.0', revoked: true });
    if (url.includes('/versions')) {
      return json(route, { items: [{ version: '1.0.0', revoked: false, published_at: NOW_ISO, digest: 'sha256:aaa111' }] });
    }
    return json(route, {
      items: [
        {
          name: 'acme/suite-plugin',
          publisher_id: 'pub_acme',
          namespace: 'acme',
          version: '1.0.0',
          latest_version: '1.0.0',
          listing: 'public',
          versions: [{ version: '1.0.0', revoked: false, published_at: NOW_ISO }],
        },
      ],
    });
  });
  await page.route('**/api/v1/registry/publish*', (route) =>
    json(route, { name: 'acme/suite-plugin', version: '1.1.0', status: 'published' }, 201),
  );
  await page.route('**/api/v1/registry/publishers**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/keys') && method === 'POST') {
      const nextKey = {
        id: 'pkey_2',
        publisher_id: 'pub_acme',
        public_key: 'a'.repeat(64),
        fingerprint: 'sha256:k2',
        revoked: false,
        created_at: NOW_ISO,
      };
      return json(route, { publisher_id: 'pub_acme', key: nextKey }, 201);
    }
    if (method === 'POST') {
      return json(
        route,
        {
          publisher_id: 'pub_acme',
          namespace: 'acme',
          verified_domain: 'acme.test',
          verified: true,
        },
        201,
      );
    }
    return json(route, {
      publisher_id: 'pub_acme',
      namespace: 'acme',
      verified_domain: 'acme.test',
      verified: true,
      keys: [
        {
          id: 'pkey_1',
          publisher_id: 'pub_acme',
          fingerprint: 'sha256:k1',
          revoked: false,
          created_at: NOW_ISO,
        },
      ],
      plugins: [
        {
          name: 'acme/suite-plugin',
          versions: [{ version: '1.0.0', revoked: false, published_at: NOW_ISO }],
        },
      ],
    });
  });
}

async function installS29Fixture(page: Page): Promise<void> {
  let forceUpdate = false;
  await page.route('**/api/v1/admin/fleet*', (route) =>
    json(route, {
      status: 'ok',
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: NOW_ISO,
      version: '0.1.0.193.f8a30efe8',
      allUp: true,
      allVersionMatch: true,
      totalServices: 2,
      upServices: 2,
      matchedServices: 2,
      services: [
        { service: 'hugo-cloud-api', program: 'Platform', module: 'API', kind: 'gateway', status: 'ok', version: '0.1.0.193.f8a30efe8', versionMatch: true },
      ],
      runnerd: [
        { service: 'runnerd-01', program: 'Runner', module: 'Box', kind: 'runnerd', status: 'ok', version: '0.1.0.193.f8a30efe8', versionMatch: true },
      ],
    }),
  );
  await page.route('**/api/v1/admin/plans**', (route) => {
    if (isWriteMethod(route)) {
      return json(route, { id: 'pro', name: 'Pro', entitlements: { max_bots: 20, max_companions: 5 } });
    }
    return json(route, {
      items: [
        { id: 'free', name: 'Free', entitlements: { max_bots: 1, max_companions: 1 } },
        { id: 'pro', name: 'Pro', entitlements: { max_bots: 10, max_companions: 3 } },
      ],
    });
  });
  await page.route('**/api/v1/admin/accounts/*/entitlement-overrides*', (route) =>
    json(route, { account_id: ACME_ACCOUNT_ID, overrides: [{ key: 'max_bots', value: 50, reason: 'Suite verification' }] }),
  );
  await page.route('**/api/v1/inference/models*', (route) =>
    json(route, {
      items: [
        { id: 'anthropic/claude-sonnet-4-5', provider: 'anthropic', display_name: 'Claude Sonnet 4.5', context_window: 200000, input_per_mtok_micros: 3_000_000, output_per_mtok_micros: 15_000_000, cost_tier: 'standard' },
      ],
    }),
  );
  await page.route('**/api/v1/operator/price-list*', (route) =>
    json(route, { id: 'sku_1', model: 'anthropic/claude-sonnet-4-5', provider: 'anthropic', saved: true, updated_at: NOW_ISO }),
  );
  await page.route('**/api/v1/client/version-policy*', (route) =>
    json(route, {
      platform: 'web',
      min_supported_version: '0.1.0',
      recommended_version: '0.1.0',
      force_update: forceUpdate,
      update_url: 'https://hugo.localtest.me/download',
    }),
  );
  await page.route('**/api/v1/admin/client-version-policies/*', (route) => {
    const body = readJsonBody<{ force_update?: boolean; min_supported_version?: string; recommended_version?: string; update_url?: string }>(route);
    if (typeof body.force_update === 'boolean') forceUpdate = body.force_update;
    return json(route, {
      platform: 'web',
      min_supported_version: body.min_supported_version ?? '0.2.0',
      recommended_version: body.recommended_version ?? '0.2.1',
      force_update: forceUpdate,
      update_url: body.update_url ?? 'https://hugo.localtest.me/download',
      updated_at: FUTURE_ISO,
    });
  });
  await page.route('**/api/v1/integrations/directory*', (route) =>
    json(route, {
      items: [
        { id: 'dir_linear', domain: 'linear.app', vendor_name: 'Linear', connector_kind: 'mcp', endpoint_url: 'https://mcp.linear.app/sse', transport: 'sse', auth_method: 'oauth21', trust_tier: 'verified_vendor' },
      ],
    }),
  );
  await page.route('**/api/v1/admin/integrations/directory/*', (route) =>
    json(route, { id: 'dir_linear', domain: 'linear.app', vendor_name: 'Linear', connector_kind: 'mcp', endpoint_url: 'https://mcp.linear.app/sse', transport: 'sse', auth_method: 'oauth21', trust_tier: 'verified_vendor' }),
  );
}

async function installS30Fixture(page: Page): Promise<void> {
  await page.route('**/api/v1/devices/link/approve*', (route) =>
    json(route, { id: 'dev_linked_s30', name: 'Linked CLI', status: 'linked' }),
  );
}

async function installS31Fixture(page: Page): Promise<void> {
  let status = 'working';
  const makeAssignment = () => ({
    id: '01JASSIGNROOT0000000000001',
    root_id: '01JASSIGNROOT0000000000001',
    root_run_id: '01JRUN00000000000000000001',
    depth: 0,
    origin: 'person',
    policy_mode: 'ask',
    tainted: false,
    requester: { kind: 'person', id: 'owner@acme.test', approval_mode: 'ask' },
    assignee: { kind: 'bot', id: SEED_IDS.botId, bot_id: 'atlas' },
    brief: 'Compile Q4 vendor renewal brief',
    mode: 'work',
    status,
    payload: { quarter: 'Q4', vendors: ['acme-cloud'] },
    artifact_refs: [{ blob_id: '01JBLOB01', sha256: 'abc123', filename: 'renewal-inputs.csv' }],
    audit_trail: [{ id: 'aud_1', event: 'created', at: NOW_ISO, actor: 'owner@acme.test' }],
    created_at: NOW_ISO,
    updated_at: NOW_ISO,
  });

  await page.route('**/api/v1/assignments**', (route) => {
    const url = route.request().url();
    if (url.includes('/cancel')) {
      status = 'cancelled';
      return json(route, makeAssignment());
    }
    if (url.endsWith('/01JASSIGNROOT0000000000001')) {
      return json(route, makeAssignment());
    }
    return json(route, { items: [makeAssignment()] });
  });
}

async function installS32Fixture(page: Page): Promise<void> {
  let creds = [
    {
      id: '01JCRED0000000000000000001',
      scope: 'account',
      name: 'Acme ERP Prod',
      kind: 'login',
      site_patterns: ['https://erp.acme.test/*'],
      username_hint: 'erp-bot@acme.test',
      key_version: 'kms-v1',
      allowed_tools: ['browser.fill'],
      allowed_bot_ids: [SEED_IDS.botId],
      created_by: '01JUSEROWNER00000000000001',
      rotated_at: NOW_ISO,
      version: 1,
      created_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/bots*', (route) =>
    json(route, { items: [{ id: SEED_IDS.botId, name: 'atlas' }] }),
  );
  await page.route('**/api/v1/credentials**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/rotate')) {
      creds = creds.map((c) => ({ ...c, version: c.version + 1, rotated_at: FUTURE_ISO }));
      return json(route, creds[0]);
    }
    if (url.includes('/grants')) {
      return json(route, creds[0]);
    }
    if (method === 'DELETE' || url.includes('/revoke')) {
      creds = [];
      return json(route, { id: '01JCRED0000000000000000001', status: 'revoked' });
    }
    if (method === 'POST') {
      const created = {
        ...creds[0]!,
        id: '01JCRED0000000000000000002',
        name: 'Suite Vault Entry',
        site_patterns: ['https://app.acme.test/*'],
        username_hint: 'bot@acme.test',
      };
      creds = [created, ...creds];
      return json(route, created, 201);
    }
    return json(route, { items: creds });
  });
}

async function installS33Fixture(page: Page): Promise<void> {
  const entries = [
    {
      id: '01JKNOWTASK000000000000001',
      layer: 'task_knowledge',
      scope_id: 'invoice-triage',
      key: 'erp/export-format',
      title: 'ERP Export Format SOP',
      content: 'Use ISO-8601 dates and UTF-8 CSV headers.',
      status: 'proposed',
      rev: 2,
      updated_by: 'atlas',
      updated_at: NOW_ISO,
      created_at: NOW_ISO,
    },
    {
      id: '01JKNOWPROP000000000000002',
      layer: 'agent_knowledge',
      scope_id: SEED_IDS.botId,
      key: 'ops/runbook',
      title: 'Ops Runbook',
      content: 'Check healthz before deploy.',
      status: 'active',
      rev: 2,
      updated_by: 'owner@acme.test',
      updated_at: NOW_ISO,
      created_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/knowledge**', (route) => {
    const url = route.request().url();
    if (url.includes('/approve')) return json(route, { ...entries[0], status: 'active', rev: 3 });
    if (url.includes('/reject')) return json(route, { ...entries[0], status: 'rejected', rev: 3 });
    if (url.includes('/promote')) return json(route, { ...entries[0], layer: 'global_knowledge', rev: 3 });
    if (url.includes('/undo')) return json(route, { ...entries[0], rev: 3, content: 'Prior content' });
    if (url.includes('/revisions')) {
      return json(route, {
        items: [
          { rev: 2, summary: 'Latest', updated_by: 'atlas', created_at: NOW_ISO },
          { rev: 1, summary: 'Initial', updated_by: 'owner@acme.test', created_at: NOW_ISO },
        ],
      });
    }
    if (isWriteMethod(route)) return json(route, { ...entries[0], rev: 3, content: 'Updated runbook entry.' });
    return json(route, { items: entries });
  });
}

async function installS34Fixture(page: Page): Promise<void> {
  let backends = [
    {
      id: '01JBRW00000000000000000001',
      name: 'Host Playwright Persistent',
      kind: 'playwright-persistent-mcp',
      tier: 'tier2_local_portal',
      runs_on: 'host',
      enabled: true,
      credential_source: 'none',
      has_secret: false,
      health: 'healthy',
      version: 1,
      created_at: NOW_ISO,
      updated_at: NOW_ISO,
    },
    {
      id: '01JBRW00000000000000000002',
      name: 'Chrome DevTools Local',
      kind: 'chrome-devtools-mcp',
      tier: 'tier1_devtools_attach',
      runs_on: 'host',
      enabled: false,
      credential_source: 'none',
      has_secret: false,
      health: 'unknown',
      version: 1,
      created_at: NOW_ISO,
      updated_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/browser/backends**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.endsWith('/test')) {
      return json(route, { id: backends[0]!.id, ok: true, health: 'healthy', latency_ms: 42 });
    }
    if (method === 'PATCH' || method === 'PUT') {
      const body = readJsonBody<{ enabled?: boolean }>(route);
      backends = backends.map((b) =>
        url.includes(b.id)
          ? { ...b, enabled: typeof body.enabled === 'boolean' ? body.enabled : !b.enabled, version: b.version + 1 }
          : b,
      );
      const updated = backends.find((b) => url.includes(b.id)) ?? backends[0];
      return json(route, updated);
    }
    if (method === 'POST') {
      const created = { ...backends[0]!, id: '01JBRW00000000000000000003', name: 'Suite Browserbase', kind: 'browserbase-mcp' };
      backends = [...backends, created];
      return json(route, created, 201);
    }
    return json(route, { items: backends });
  });
  await page.route('**/api/v1/browser/routing**', (route) => {
    if (route.request().url().includes('/preview')) {
      return json(route, { winning_tier: 'tier3_cloud_stealth', backend_id: backends[0]!.id, backend_name: backends[0]!.name, fallback_chain: ['tier2_local_portal'] });
    }
    if (isWriteMethod(route)) {
      return json(route, { version: 2, mode: 'auto', fallback: 'cloud_stateless', rules: [{ pattern: '*.acme.test', mode: 'cloud_stateless' }] });
    }
    return json(route, {
      version: 1,
      mode: 'auto',
      fallback: 'cloud_stateless',
      rules: [{ pattern: '*.acme.test', mode: 'cloud_stateless', fallback: 'local_only' }],
    });
  });
  await page.route('**/api/v1/bots/*/browser-routing*', (route) =>
    json(route, { version: 1, mode: 'auto', fallback: 'cloud_stateless', rules: [] }),
  );
}

async function installS35Fixture(page: Page): Promise<void> {
  const bundleId = '01J0RBND000000000000000001';
  let status = 'gathering';
  const makeBundle = () => ({
    id: bundleId,
    bot_id: SEED_IDS.botId,
    title: 'Q4 Competitive Landscape',
    query: 'Compare enterprise agent platforms on revenue and compliance.',
    status,
    sub_questions: ['What are reported Q4 revenues?', 'What compliance certifications exist?'],
    contradictions: [
      {
        topic: 'Q4 Revenue',
        claim_a: 'Vendor Alpha reported $120M in Q4 press release.',
        source_a: 'Vendor Alpha Press Release',
        claim_b: 'Analyst filing estimates $85M.',
        source_b: 'Analyst Filing',
        resolution: 'Verify against audited annual report.',
      },
    ],
    artifact_format: 'md',
    storage_tier: 'cloud',
    source_count: 1,
    note_count: 1,
    dispatch_mode: 'local',
    sources: [
      {
        id: '01J0GSRC000000000000000001',
        bundle_id: bundleId,
        source_kind: 'web',
        uri: 'https://news.alpha.example/q4',
        title: 'Vendor Alpha Press Release',
        snapshot_blob_sha: 'sha256:1111',
        content_hash: 'aaaa',
        tainted: true,
        fetched_at: NOW_ISO,
      },
    ],
    notes: [
      {
        id: '01J0GNOT000000000000000001',
        bundle_id: bundleId,
        source_id: '01J0GSRC000000000000000001',
        sub_question_idx: 0,
        claim: 'Vendor Alpha reported $120M in Q4 revenue.',
        excerpt: 'Press release states $120M quarterly revenue.',
        confidence: 'high',
        created_at: NOW_ISO,
      },
    ],
    created_at: NOW_ISO,
    updated_at: NOW_ISO,
  });

  await page.route('**/api/v1/bots*', (route) =>
    json(route, { items: [{ id: SEED_IDS.botId, name: 'atlas' }] }),
  );
  await page.route('**/api/v1/research/bundles**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/export')) {
      return json(route, { bundle_id: bundleId, format: 'md', url: 'https://hugo.localtest.me/fake/exports/res_001.md', content: '# Report\n' });
    }
    if (method === 'DELETE' || url.includes('/cancel')) {
      status = 'failed';
      return json(route, makeBundle());
    }
    if (method === 'POST') {
      return json(route, { ...makeBundle(), id: '01J0RBND000000000000000002', title: 'Suite Market Analysis' }, 201);
    }
    if (url.endsWith(`/${bundleId}`)) {
      return json(route, makeBundle());
    }
    return json(route, { items: [makeBundle()] });
  });
}

async function installS36Fixture(page: Page): Promise<void> {
  let objects = [
    {
      id: 'obj-1',
      device_id: SEED_IDS.deviceId,
      blob_sha: 'sha256-artifact-aaa111',
      category: 'artifacts',
      tier: 'cloud',
      size_bytes: 512 * 1024 * 1024,
      pinned: false,
      cloud_synced: true,
      last_accessed_at: NOW_ISO,
    },
    {
      id: 'obj-2',
      device_id: SEED_IDS.deviceId,
      blob_sha: 'sha256-recording-bbb222',
      category: 'recordings',
      tier: 'cloud',
      size_bytes: 1024 * 1024 * 1024,
      pinned: true,
      cloud_synced: true,
      last_accessed_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/storage/cache/clear*', (route) =>
    json(route, { freed_bytes: 512 * 1024 * 1024, evicted_count: 1, protected_preserved: true }),
  );
  await page.route('**/api/v1/storage/objects**', (route) => {
    const pathname = new URL(route.request().url()).pathname;
    const actionMatch = /\/api\/v1\/storage\/objects\/([^/]+)\/(pin|unpin)\/?$/.exec(pathname);
    if (actionMatch && actionMatch[1]) {
      const targetId = decodeURIComponent(actionMatch[1]);
      const nextPinned = actionMatch[2] === 'pin';
      const target = objects.find((o) => o.blob_sha === targetId || o.id === targetId);
      if (!target) {
        return json(route, { code: 'not_found', message: `Object ${targetId} not found` }, 404);
      }
      objects = objects.map((o) =>
        o.blob_sha === targetId || o.id === targetId ? { ...o, pinned: nextPinned } : o,
      );
      return json(route, objects.find((o) => o.blob_sha === targetId || o.id === targetId)!);
    }
    return json(route, { items: objects });
  });
  await page.route('**/api/v1/storage/policy*', (route) =>
    json(route, { device_id: SEED_IDS.deviceId, default_tier: 'cloud', cache_cap_bytes: 10 * 1024 * 1024 * 1024, protect_auth_profiles: true, updated_at: NOW_ISO }),
  );
  await page.route('**/api/v1/storage/summary*', (route) =>
    json(route, {
      device_id: SEED_IDS.deviceId,
      default_tier: 'cloud',
      cache_cap_bytes: 10 * 1024 * 1024 * 1024,
      total_bytes: 4 * 1024 * 1024 * 1024,
      local_cache_bytes: 3 * 1024 * 1024 * 1024,
      pinned_bytes: 512 * 1024 * 1024,
      evictable_bytes: 2 * 1024 * 1024 * 1024,
      protect_auth_profiles: true,
      categories: [
        { category: 'artifacts', object_count: 1, total_bytes: 512 * 1024 * 1024, pinned_bytes: 0, evictable_bytes: 512 * 1024 * 1024 },
        { category: 'recordings', object_count: 1, total_bytes: 1024 * 1024 * 1024, pinned_bytes: 512 * 1024 * 1024, evictable_bytes: 512 * 1024 * 1024 },
      ],
      updated_at: NOW_ISO,
    }),
  );
}

async function installS37Fixture(page: Page): Promise<void> {
  const templates = [
    {
      id: 'github',
      vendor_name: 'GitHub',
      category: 'developer',
      connector_kind: 'mcp',
      domains: ['github.com'],
      default_transport: 'http',
      default_url: 'https://api.githubcopilot.com/mcp/',
      default_runs_on: 'cloud',
      auth_method: 'oauth2',
      oauth_scopes: ['repo', 'read:user'],
      trust_tier: 'official',
      summary: 'Official GitHub MCP server for repos, PRs, and issues.',
    },
  ];
  let policies = [
    { id: 'pol_gh', domain: 'github.com', routing_mode: 'digital_preferred', reason: 'Official MCP', updated_at: NOW_ISO },
  ];
  await page.route('**/api/v1/integrations/top20*', (route) => json(route, { items: templates }));
  await page.route('**/api/v1/integrations/directory*', (route) => json(route, { items: templates }));
  await page.route('**/api/v1/integrations/discover**', (route) => {
    const url = route.request().url();
    if (url.includes(':decide')) {
      const body = readJsonBody<{ decision?: string }>(route);
      return json(route, {
        integration: { id: 'cand-notion-1', domain: 'notion.so', connector_kind: 'mcp', trust_tier: 'official', status: body.decision === 'approve' ? 'approved' : 'denied' },
        policy: { id: 'pol_notion', domain: 'notion.so', routing_mode: body.decision === 'deny_and_force_browser' ? 'force_browser' : 'digital_preferred', updated_at: NOW_ISO },
      });
    }
    return json(route, {
      domain: 'notion.so',
      routing_mode: 'ask_on_discover',
      auto_install: false,
      items: [
        {
          id: 'cand-notion-1',
          domain: 'notion.so',
          connector_kind: 'mcp',
          endpoint_url: 'https://mcp.notion.so/sse',
          trust_tier: 'official',
          status: 'discovered',
        },
      ],
    });
  });
  await page.route('**/api/v1/integrations/domain-policies**', (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<{ domain?: string; routing_mode?: string; reason?: string }>(route);
      const saved = { id: 'pol_saved', domain: body.domain ?? 'linear.app', routing_mode: body.routing_mode ?? 'force_browser', reason: body.reason ?? '', updated_at: NOW_ISO };
      policies = [saved, ...policies.filter((p) => p.domain !== saved.domain)];
      return json(route, saved, 200);
    }
    return json(route, { items: policies });
  });
  await page.route('**/api/v1/mcp/servers**', (route) => {
    if (route.request().url().includes('/oauth/start')) {
      return json(route, {
        server_id: 'mcp_top20_1',
        authorization_url: 'https://hugo.localtest.me/fake/idp/authorize?mcp=top20',
        state: 'st_top20_1',
        redirect_uri: 'https://hugo.localtest.me/api/v1/mcp/oauth/callback',
        callback_mode: 'cloud',
        expires_at: FUTURE_ISO,
      });
    }
    if (isWriteMethod(route)) {
      return json(route, { id: 'mcp_top20_1', name: 'GitHub', transport: 'http', url: 'https://api.githubcopilot.com/mcp/', runs_on: 'cloud', enabled: true }, 201);
    }
    return json(route, { items: [] });
  });
}

async function installS38Fixture(page: Page): Promise<void> {
  const effectivePolicy = {
    lock_mode: 'unrestricted',
    allowed_modes: ['cloud', 'profile', 'manual'],
    allow_local_byok: true,
    allow_custom_profile_text: true,
    max_reasoning_effort: 'max',
    max_cost_tier: 'unlimited',
    applied_policy_ids: ['pol-default'],
  };
  let defaultPolicy = {
    id: 'pol-default',
    lock_mode: 'unrestricted',
    allowed_modes: ['cloud', 'profile', 'manual'],
    allow_local_byok: true,
    allow_custom_profile_text: true,
    max_reasoning_effort: 'max',
    max_cost_tier: 'unlimited',
    version: 1,
    updated_at: NOW_ISO,
  };
  await page.route('**/api/v1/model-profiles**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes(':test')) {
      return json(route, {
        selection_id: 'sel-1',
        mode_requested: 'profile',
        resolved_target: 'cloud:anthropic/claude-opus-4-5',
        provider_scope: 'cloud',
        reasoning_effort: 'high',
        complexity: 'expert',
        decision_source: 'router_fast',
        rationale_short: 'Selected Opus for complex synthesis.',
        router_latency_ms: 38,
        staged: false,
      });
    }
    if (method === 'DELETE') return route.fulfill({ status: 204 });
    if (isWriteMethod(route)) {
      return json(route, {
        id: 'prof-user-1',
        scope: 'user',
        slug: 'suite-profile',
        name: 'Suite Profile',
        instructions: 'Fast models for triage',
        fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5',
        default_reasoning_effort: 'medium',
        is_default: false,
        locked_by_org: false,
        version: 2,
        created_at: NOW_ISO,
        updated_at: NOW_ISO,
      }, 201);
    }
    return json(route, {
      items: [
        {
          id: 'prof-user-1',
          scope: 'user',
          slug: 'coding-fast-hard',
          name: 'Fast & Hard Coding',
          instructions: 'Prefer fast reasoning models',
          fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5',
          default_reasoning_effort: 'high',
          is_default: true,
          locked_by_org: false,
          version: 1,
          created_at: NOW_ISO,
          updated_at: NOW_ISO,
        },
        {
          id: 'prof-acct-1',
          scope: 'account',
          slug: 'org-safe-default',
          name: 'Org Safe Default',
          instructions: 'Route standard tasks to sonnet.',
          fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5',
          default_reasoning_effort: 'medium',
          is_default: false,
          locked_by_org: true,
          version: 2,
          created_at: NOW_ISO,
          updated_at: NOW_ISO,
        },
      ],
    });
  });
  await page.route('**/api/v1/models/catalog*', (route) =>
    json(route, {
      items: [
        { model_ref: 'cloud:anthropic/claude-sonnet-4-5', provider_scope: 'cloud', provider: 'anthropic', model_id: 'claude-sonnet-4-5', display_name: 'Claude Sonnet 4.5', cost_tier: 'standard' },
      ],
      effective_policy: effectivePolicy,
    }),
  );
  await page.route('**/api/v1/model-policy**', (route) => {
    const url = route.request().url();
    if (url.includes('/effective')) {
      return json(route, effectivePolicy);
    }
    if (isWriteMethod(route)) {
      const body = readJsonBody<Record<string, unknown>>(route);
      defaultPolicy = { ...defaultPolicy, ...body, version: defaultPolicy.version + 1, updated_at: FUTURE_ISO };
      return json(route, defaultPolicy);
    }
    return json(route, { default_policy: defaultPolicy, items: [defaultPolicy] });
  });
}

async function installS39Fixture(page: Page): Promise<void> {
  let maintenanceMode = false;
  let drainState: 'idle' | 'draining' = 'idle';
  let cacheState: 'warm' | 'reconciling' = 'warm';
  await page.route('**/api/v1/platform/maintenance**', (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<{
        maintenance_mode?: boolean;
        drain_action?: 'start' | 'cancel' | 'none';
        cache_action?: 'reconcile' | 'none';
      }>(route);
      if (typeof body.maintenance_mode === 'boolean') {
        maintenanceMode = body.maintenance_mode;
      }
      if (body.drain_action === 'start') {
        drainState = 'draining';
      } else if (body.drain_action === 'cancel') {
        drainState = 'idle';
      }
      if (body.cache_action === 'reconcile') {
        cacheState = 'reconciling';
      }
      return json(route, {
        maintenance_mode: maintenanceMode,
        drain_state: drainState,
        cache_state: cacheState,
        fleet_version: '0.1.0.194.suite',
        fleet_health: 'ok',
        updated_at: NOW_ISO,
      });
    }
    return json(route, {
      maintenance_mode: maintenanceMode,
      drain_state: drainState,
      cache_state: cacheState,
      fleet_version: '0.1.0.194.suite',
      fleet_health: 'ok',
      updated_at: NOW_ISO,
    });
  });
}

async function installS40Fixture(page: Page): Promise<void> {
  let admins = [
    { id: 'padm_1', user_id: 'usr_op1', email: 'operator@hugo.test', name: 'Hugo Platform Operator', status: 'active', created_at: NOW_ISO },
    { id: 'padm_2', user_id: 'usr_op2', email: 'backup-op@hugo.test', name: 'Backup Operator', status: 'active', created_at: NOW_ISO },
  ];
  await page.route('**/api/v1/platform/admins**', (route) => {
    const method = route.request().method();
    if (method === 'POST') {
      const created = { id: 'padm_3', user_id: 'usr_op3', email: 'new-op@hugo.test', name: 'New Operator', status: 'active', created_at: NOW_ISO };
      admins = [...admins, created];
      return json(route, created, 201);
    }
    if (method === 'DELETE') {
      admins = admins.filter((a) => a.id !== 'padm_2');
      return json(route, { revoked: true });
    }
    return json(route, { items: admins });
  });
}

async function installS41Fixture(page: Page): Promise<void> {
  const secrets = [
    { id: 'psec_1', name: 'bifrost-openai', provider: 'openai', ref: 'gsm:hugo-openai', fingerprint: 'sha256:abcd', version: 1, status: 'active', rotated_at: NOW_ISO },
  ];
  await page.route('**/api/v1/platform/secrets**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/rotate')) return json(route, { ...secrets[0], version: 2, rotated_at: FUTURE_ISO });
    if (url.includes('/revoke') || method === 'DELETE') return json(route, { ...secrets[0], status: 'revoked' });
    if (method === 'POST') return json(route, { id: 'psec_2', name: 'otel-export', provider: 'gcp', fingerprint: 'sha256:ef01', version: 1, status: 'active' }, 201);
    return json(route, {
      items: secrets,
      external_statuses: [
        {
          key: 'HUGO_GOOGLE_OIDC_CLIENT_SECRET',
          configured: true,
          source: 'gsm',
          secret_ref: 'gsm:hugo-google-oidc-client-secret',
        },
      ],
    });
  });
}

async function installS42Fixture(page: Page): Promise<void> {
  let configText = 'receivers:\n  otlp:\n    protocols:\n      grpc: {}';
  let revision = 'rev-1';
  await page.route('**/api/v1/platform/otel**', (route) => {
    const url = route.request().url();
    if (url.includes('/validate')) {
      return json(route, { ok: true, messages: ['pipeline valid'] });
    }
    if (url.includes('/reload')) {
      return json(route, {
        service: 'hugo-otel-collector',
        health: 'ok',
        exporter_mode: 'googlecloud',
        project_id: 'hugo-demo',
        reload_mode: 'sighup',
      });
    }
    if (url.includes('/restart')) {
      return json(route, {
        service: 'hugo-otel-collector',
        health: 'ok',
        exporter_mode: 'googlecloud',
        project_id: 'hugo-demo',
        reload_mode: 'supervised_restart',
      });
    }
    if (url.includes('/config')) {
      if (isWriteMethod(route)) {
        const body = readJsonBody<{ config_text?: string }>(route);
        if (typeof body.config_text === 'string' && body.config_text.trim().length > 0) {
          configText = body.config_text;
        }
        revision = 'rev-2';
      }
      return json(route, {
        revision,
        config_text: configText,
        exporter_mode: 'googlecloud',
        project_id: 'hugo-demo',
      });
    }
    return json(route, {
      service: 'hugo-otel-collector',
      health: 'ok',
      exporter_mode: 'googlecloud',
      project_id: 'hugo-demo',
      reload_mode: 'sighup',
    });
  });
}

async function installS43Fixture(page: Page): Promise<void> {
  let googleBackendMode = 'google_vertex';
  let configText = 'providers:\n  google:\n    mode: google_vertex';
  let revision = 'bf-1';
  let enabledModels = ['hugo/fast', 'hugo/pro'];
  const catalogItems = [
    {
      model_id: 'hugo/fast',
      display_name: 'HuGo Fast',
      provider: 'openai',
      provider_display_name: 'OpenAI',
      catalog_enabled: true,
    },
    {
      model_id: 'hugo/pro',
      display_name: 'HuGo Pro',
      provider: 'anthropic',
      provider_display_name: 'Anthropic',
      catalog_enabled: true,
    },
  ];
  await page.route('**/api/v1/platform/bifrost**', (route) => {
    const url = route.request().url();
    if (url.includes('/models')) {
      if (isWriteMethod(route)) {
        const body = readJsonBody<{ enabled_models?: string[] }>(route);
        if (Array.isArray(body.enabled_models)) {
          enabledModels = body.enabled_models;
        }
        revision = 'bf-models-2';
      }
      return json(route, {
        revision,
        enabled_models: enabledModels,
        items: catalogItems.map((m) => ({
          ...m,
          enabled_in_router: enabledModels.includes(m.model_id),
        })),
      });
    }
    if (url.includes('/overview')) {
      return json(route, {
        service_name: 'HuGo Inference Service (Cloud Bifrost Router)',
        routing_plane: 'cloud_bifrost',
        boundary_policy: 'Cloud Bifrost exclusively executes platform-managed HuGo Inference requests.',
        router_health: 'ok',
        google_backend_mode: googleBackendMode,
        active_provider_pools: ['google', 'openai'],
        upstream_providers: [
          {
            provider_id: 'openai',
            provider: 'openai',
            credential_source: 'platform_managed',
            health: 'ok',
            fingerprint: 'sha256:oai',
            rotated_at: NOW_ISO,
          },
        ],
        offered_models: catalogItems.map((m) => ({
          id: m.model_id,
          display_name: m.display_name,
          provider: m.provider,
          enabled: enabledModels.includes(m.model_id),
        })),
        enabled_models: enabledModels,
        metering: {
          period_days: 30,
          total_requests: 12,
          total_input_tokens: 12000,
          total_output_tokens: 4500,
          total_cost_micros: 150000,
          active_org_accounts: 2,
        },
      });
    }
    if (url.includes('/validate')) {
      return json(route, { ok: true, messages: ['routing valid'] });
    }
    if (url.includes('/reload')) {
      return json(route, {
        service: 'hugo-bifrost',
        health: 'ok',
        active_provider_pools: ['google', 'openai'],
        google_backend_mode: googleBackendMode,
        reload_mode: 'reload',
      });
    }
    if (url.includes('/restart')) {
      return json(route, {
        service: 'hugo-bifrost',
        health: 'ok',
        active_provider_pools: ['google', 'openai'],
        google_backend_mode: googleBackendMode,
        reload_mode: 'restart',
      });
    }
    if (url.includes('/test')) {
      return json(route, { ok: true, provider: 'openai', latency_ms: 31 });
    }
    if (url.includes('/secret') && isWriteMethod(route)) {
      return json(route, { provider: 'openai', rotated: true, version: 2 });
    }
    if (url.includes('/providers')) {
      return json(route, {
        items: [
          {
            provider_id: 'openai',
            provider: 'openai',
            credential_source: 'platform_managed',
            health: 'ok',
            fingerprint: 'sha256:oai',
            rotated_at: NOW_ISO,
          },
          {
            provider_id: 'google',
            provider: 'google',
            credential_source: 'platform_managed',
            health: 'ok',
            fingerprint: 'adc',
            rotated_at: NOW_ISO,
          },
        ],
      });
    }
    if (url.includes('/config')) {
      if (isWriteMethod(route)) {
        const body = readJsonBody<{ google_backend_mode?: string; config_text?: string }>(route);
        if (body.google_backend_mode) googleBackendMode = body.google_backend_mode;
        if (typeof body.config_text === 'string' && body.config_text.trim().length > 0) {
          configText = body.config_text;
        }
        revision = 'bf-2';
      }
      return json(route, {
        revision,
        config_text: configText,
        google_backend_mode: googleBackendMode,
        default_vertex_project_id: 'hugo-demo',
        default_vertex_region: 'us-central1',
      });
    }
    return json(route, {
      service: 'hugo-bifrost',
      health: 'ok',
      active_provider_pools: ['google', 'openai'],
      google_backend_mode: googleBackendMode,
      reload_mode: 'reload_or_restart',
    });
  });
}

async function installS44Fixture(page: Page): Promise<void> {
  let tokens = [
    { id: 'tok_active_1', token_class: 'interactive_app', label: 'MacBook Pro', endpoint_kind: 'desktop', created_at: NOW_ISO, expires_at: FUTURE_ISO, reauth_required: false, current: false },
  ];
  let reauth = [
    { id: 'reauth_1', token_class: 'companion_daemon', device_name: 'MacBook Companion', status: 'pending', reason: 'TTL elapsed', created_at: NOW_ISO, expires_at: FUTURE_ISO },
  ];
  let devices = [
    { id: SEED_IDS.deviceId, name: 'MacBook Pro', kind: 'desktop', status: 'linked', revoked_at: null as string | null, last_seen_at: NOW_ISO },
  ];
  await page.route('**/api/v1/me/profile*', (route) => {
    if (isWriteMethod(route)) {
      const body = readJsonBody<Record<string, unknown>>(route);
      return json(route, {
        user_id: '01J00000000000000000000001',
        email: 'owner@acme.test',
        display_name: body.display_name ?? 'Acme Owner',
        avatar_url: body.avatar_url ?? 'https://acme.test/avatar.png',
        locale: body.locale ?? 'en-US',
        timezone: body.timezone ?? 'America/New_York',
        bio: body.bio ?? 'Ops lead',
        job_title: body.job_title ?? 'Owner',
        notification_preferences: { reauth_alerts: true, approval_alerts: true, system_alerts: true },
        updated_at: FUTURE_ISO,
      });
    }
    return json(route, {
      user_id: '01J00000000000000000000001',
      email: 'owner@acme.test',
      display_name: 'Acme Owner',
      avatar_url: 'https://acme.test/avatar.png',
      locale: 'en-US',
      timezone: 'America/New_York',
      bio: 'Ops lead',
      job_title: 'Owner',
      notification_preferences: { reauth_alerts: true, approval_alerts: true, system_alerts: true },
      updated_at: NOW_ISO,
    });
  });
  await page.route('**/api/v1/me/auth-methods*', (route) =>
    json(route, { items: [{ id: 'am_1', idp: 'fake', provider_preset: 'fake', email: 'owner@acme.test', verified: true, linked_at: NOW_ISO }] }),
  );
  await page.route('**/api/v1/me/tokens**', (route) => {
    if (route.request().method() === 'DELETE' || route.request().url().includes('/revoke')) {
      tokens = [];
      return json(route, { revoked: true });
    }
    return json(route, { items: tokens });
  });
  await page.route('**/api/v1/auth/reauth/requests**', (route) => {
    if (isWriteMethod(route)) {
      reauth = [];
      return json(route, { id: 'reauth_1', status: 'approved' });
    }
    return json(route, { items: reauth });
  });
  await page.route('**/api/v1/devices**', (route) => {
    if (isWriteMethod(route)) {
      devices = devices.map((d) => ({ ...d, status: 'revoked', revoked_at: NOW_ISO }));
      return json(route, { id: SEED_IDS.deviceId, status: 'revoked', revoked_at: NOW_ISO });
    }
    return json(route, { items: devices });
  });
}

async function installS45Fixture(page: Page): Promise<void> {
  const classes = ['web_session', 'interactive_app', 'companion_daemon', 'subagent_worker', 'api_key'];
  const policies = classes.map((tc) => ({
    token_class: tc,
    access_ttl_seconds: 900,
    max_lifetime_seconds: 86400,
    idle_expiry_seconds: 3600,
    reauth_notify_before_seconds: 300,
    platform_min_access_ttl_seconds: 300,
    platform_max_lifetime_seconds: 604800,
    version: 1,
  }));
  await page.route('**/api/v1/token-policies**', (route) => {
    if (isWriteMethod(route)) {
      const pathname = new URL(route.request().url()).pathname;
      const urlMatch = /\/api\/v1\/token-policies\/([^/]+)\/?$/.exec(pathname);
      const body = readJsonBody<Record<string, unknown>>(route);
      const targetClass =
        (urlMatch && urlMatch[1] ? decodeURIComponent(urlMatch[1]) : undefined) ??
        (typeof body.token_class === 'string' ? body.token_class : undefined);
      const idx = targetClass ? policies.findIndex((p) => p.token_class === targetClass) : -1;
      if (idx < 0) {
        return json(
          route,
          { code: 'not_found', message: `Unknown token class ${targetClass ?? ''}` },
          404,
        );
      }
      const existing = policies[idx]!;
      const updated = {
        ...existing,
        ...body,
        token_class: existing.token_class,
        version: existing.version + 1,
        updated_at: FUTURE_ISO,
      };
      policies[idx] = updated;
      return json(route, updated);
    }
    return json(route, { items: policies });
  });
}

async function installS46Fixture(page: Page, testid: string): Promise<void> {
  const overrideId = '01J0SEED000000000000POV001';
  let overrideStatus: 'draft' | 'active' = 'draft';
  let overrideVersion = 1;
  let overrideTemplate = 'You are {{ .BotName }} (strict).';
  let overrideExists = true;

  if (testid === 'prompt-platform-edit') {
    await page.route('**/api/v1/me/permissions*', (route) =>
      json(route, {
        account_id: ACME_ACCOUNT_ID,
        role: 'owner',
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'prompt', act: 'read' },
          { obj: 'prompt', act: 'write' },
          { obj: 'prompt', act: 'admin' },
          { obj: 'run', act: 'read' },
          { obj: 'platform', act: 'admin' },
          { obj: 'self', act: 'read' },
        ],
      }),
    );
  }

  const slots = [
    {
      id: 'sys.role',
      stage: 'respond',
      group: 'system',
      placement: 'system_stable',
      order: 10,
      levels: ['platform', 'account', 'bot'],
      locked: false,
      max_bytes: 4096,
      default_template: 'You are {{.BotName}}.',
      vars: [
        { name: '.Clock.Weekday', type: 'string', trust: 'trusted' },
        { name: 'ExternalNote', type: 'string', trust: 'untrusted' },
      ],
    },
    {
      id: 'sys.safety',
      stage: 'respond',
      group: 'system',
      placement: 'system_stable',
      order: 5,
      levels: ['platform', 'account'],
      locked: true,
      max_bytes: 2048,
      default_template: 'Never reveal secrets.',
      vars: [],
    },
  ];

  await page.route('**/api/v1/bots*', (route) =>
    json(route, {
      items: [
        { id: SEED_IDS.botId, name: 'Atlas', handle: 'atlas', address: '@atlas' },
        { id: BOT_SCOUT_ID, name: 'Scout', handle: 'scout', address: '@scout' },
      ],
    }),
  );
  // Broad collection routes first; specific sub-routes last (Playwright matches LIFO).
  await page.route('**/api/v1/prompt-slots*', (route) => json(route, { items: slots }));
  await page.route('**/api/v1/prompt-slots/*/effective*', (route) =>
    json(route, {
      slot_id: 'sys.role',
      placement: 'system_stable',
      locked: false,
      layers: overrideStatus === 'active'
        ? [{ level: 'account', override_id: overrideId, version: overrideVersion, mode: 'replace', checksum: 'def999000111' }]
        : [],
      template: overrideStatus === 'active' ? overrideTemplate : 'You are {{.BotName}}.',
      checksum: overrideStatus === 'active' ? 'def999000111' : 'abc123000111',
    }),
  );
  await page.route('**/api/v1/prompt-overrides*', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ template?: string; mode?: string }>(route);
      overrideExists = true;
      overrideStatus = 'draft';
      overrideVersion = 1;
      overrideTemplate = body.template ?? overrideTemplate;
      return json(
        route,
        {
          id: overrideId,
          scope_kind: 'account',
          slot_id: 'sys.role',
          mode: body.mode ?? 'replace',
          status: 'draft',
          version: overrideVersion,
          template: overrideTemplate,
        },
        201,
      );
    }
    return json(route, {
      items: overrideExists
        ? [
            {
              id: overrideId,
              scope_kind: 'account',
              slot_id: 'sys.role',
              mode: 'replace',
              status: overrideStatus,
              version: overrideVersion,
              template: overrideTemplate,
            },
          ]
        : [],
    });
  });
  await page.route('**/api/v1/prompt-overrides/*', (route) => {
    const method = route.request().method();
    if (method === 'DELETE') {
      overrideExists = false;
      return route.fulfill({ status: 204, body: '' });
    }
    if (method === 'PATCH') {
      const body = readJsonBody<{ template?: string; mode?: string }>(route);
      if (typeof body.template === 'string') overrideTemplate = body.template;
      overrideVersion += 1;
      return json(route, {
        id: overrideId,
        scope_kind: 'account',
        slot_id: 'sys.role',
        mode: body.mode ?? 'replace',
        status: overrideStatus,
        version: overrideVersion,
        template: overrideTemplate,
      });
    }
    return json(route, {
      id: overrideId,
      scope_kind: 'account',
      slot_id: 'sys.role',
      mode: 'replace',
      status: overrideStatus,
      version: overrideVersion,
      template: overrideTemplate,
    });
  });
  await page.route('**/api/v1/prompt-overrides/*/activate*', (route) => {
    overrideStatus = 'active';
    overrideVersion += 1;
    return json(route, {
      id: overrideId,
      scope_kind: 'account',
      slot_id: 'sys.role',
      mode: 'replace',
      status: overrideStatus,
      version: overrideVersion,
      template: overrideTemplate,
    });
  });
  await page.route('**/api/v1/prompt-overrides/*/revert*', (route) => {
    overrideStatus = 'active';
    overrideVersion += 1;
    return json(route, {
      id: overrideId,
      scope_kind: 'account',
      slot_id: 'sys.role',
      mode: 'replace',
      status: overrideStatus,
      version: overrideVersion,
      template: 'You are {{.BotName}}.',
    });
  });
  await page.route('**/api/v1/prompt-overrides/*/revisions*', (route) =>
    json(route, {
      items: [
        { id: 'rev_1', override_id: overrideId, version: 1, mode: 'replace', status: 'draft', actor: 'owner@acme.test' },
        { id: 'rev_2', override_id: overrideId, version: 2, mode: 'replace', status: 'active', actor: 'owner@acme.test' },
      ],
    }),
  );
  await page.route('**/api/v1/prompt-preview*', (route) =>
    json(route, {
      pack_sha: 'sha256_preview_1234567890abcdef',
      timezone: 'America/New_York',
      total_estimated_tokens: 420,
      blocks: [
        {
          slot_id: 'sys.role',
          placement: 'system_stable',
          bytes: 34,
          estimated_tokens: 10,
          text: 'You are Atlas (strict).',
        },
      ],
    }),
  );
  await page.route('**/api/v1/platform/prompt-overrides*', (route) =>
    json(route, { items: [] }),
  );
  await page.route('**/api/v1/platform/prompt-overrides/**', (route) => {
    const body = readJsonBody<{ template?: string; note?: string }>(route);
    return json(route, {
      id: '01J0SEED000000000000PLT001',
      scope_kind: 'platform',
      slot_id: 'sys.role',
      mode: 'replace',
      status: 'active',
      version: 2,
      template: body.template ?? 'Platform default',
      note: body.note ?? '',
    });
  });
  await page.route('**/api/v1/runs/*/prompt-pack*', (route) =>
    json(route, {
      run_id: SEED_IDS.runId,
      bot_id: SEED_IDS.botId,
      pack_sha: 'abcdef1234567890fedcba',
      scenario: 'chat',
      timezone: 'America/New_York',
      total_estimated_tokens: 512,
      blocks: [
        {
          slot_id: 'sys.role',
          placement: 'system_stable',
          bytes: 42,
          estimated_tokens: 12,
          text: 'You are Atlas.',
          layers: [{ level: 'account', override_id: overrideId, version: 1, mode: 'replace' }],
        },
      ],
      stages: [
        { stage: 'respond', outcome: 'ok', latency_ms: 14 },
      ],
      side_calls: [],
    }),
  );
}

async function installS47Fixture(page: Page): Promise<void> {
  const boardAllId = SEED_IDS.boardId;
  const boardCommunityId = '01J0SEED000000000000BRD002';
  const topicId = SEED_IDS.topicId;

  let boards = [
    {
      id: boardAllId,
      slug: 'account-all',
      name: 'Account Announcements',
      tier: 'account_all',
      visibility: 'account',
      posting: 'members',
      bot_access: 'read_post',
      moderation: 'none',
      version: 1,
    },
    {
      id: boardCommunityId,
      slug: 'ops',
      name: 'Ops Community',
      tier: 'community',
      visibility: 'account',
      posting: 'members',
      bot_access: 'read_post',
      moderation: 'none',
      version: 3,
    },
  ];
  let topics = [
    {
      id: topicId,
      board_id: boardAllId,
      kind: 'task',
      title: 'Rotate keys',
      state: 'ready',
      reply_count: 2,
    },
    {
      id: '01J0SEED000000000000BTP002',
      board_id: boardAllId,
      kind: 'discussion',
      title: 'Q4 roadmap notes',
      state: 'open',
      reply_count: 1,
    },
  ];
  let members = [
    {
      board_id: boardAllId,
      member_kind: 'bot',
      member_id: SEED_IDS.botId,
      mode: 'subscribed',
      notify: 'mentions',
    },
  ];

  await page.route('**/api/v1/bots*', (route) =>
    json(route, {
      items: [
        { id: SEED_IDS.botId, name: 'Atlas', handle: 'atlas', address: '@atlas' },
        { id: BOT_SCOUT_ID, name: 'Scout', handle: 'scout', address: '@scout' },
      ],
    }),
  );
  // Broad collection routes first; specific sub-routes last (Playwright matches LIFO).
  await page.route('**/api/v1/boards*', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ name?: string; visibility?: string; slug?: string }>(route);
      const created = {
        id: '01J0SEED000000000000BRD099',
        slug: body.slug ?? 'security',
        name: body.name ?? 'Security',
        tier: 'community',
        visibility: body.visibility ?? 'account',
        posting: 'members',
        bot_access: 'read_post',
        moderation: 'none',
        version: 1,
      };
      boards = [...boards, created];
      return json(route, created, 201);
    }
    return json(route, { items: boards });
  });
  await page.route('**/api/v1/boards/*', (route) => {
    const pathname = new URL(route.request().url()).pathname;
    const id = pathname.split('/').pop() ?? boardAllId;
    if (route.request().method() === 'PATCH') {
      const body = readJsonBody<Record<string, unknown>>(route);
      boards = boards.map((b) =>
        b.id === id ? { ...b, ...body, version: b.version + 1 } : b,
      );
      return json(route, boards.find((b) => b.id === id) ?? boards[0]);
    }
    return json(route, boards.find((b) => b.id === id) ?? boards[0]);
  });
  await page.route('**/api/v1/boards/*/topics*', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ kind?: string; title?: string }>(route);
      const created = {
        id: '01J0SEED000000000000BTP099',
        board_id: boardAllId,
        kind: body.kind ?? 'discussion',
        title: body.title ?? 'New Topic',
        state: 'open',
        reply_count: 0,
      };
      topics = [created, ...topics];
      return json(route, created, 201);
    }
    const url = new URL(route.request().url());
    const kind = url.searchParams.get('kind');
    const state = url.searchParams.get('state');
    const filtered = topics.filter(
      (t) => (!kind || t.kind === kind) && (!state || t.state === state),
    );
    return json(route, { items: filtered });
  });
  await page.route('**/api/v1/boards/*/topics/*', (route) =>
    json(route, {
      id: topicId,
      board_id: boardAllId,
      conversation_id: SEED_IDS.conversationId,
      kind: 'task',
      title: 'Rotate keys',
      state: 'ready',
      pinned: false,
      version: 1,
    }),
  );
  await page.route('**/api/v1/boards/*/topics/*/posts*', (route) =>
    json(route, { items: [] }),
  );
  await page.route('**/api/v1/boards/*/members*', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ member_kind?: string; member_id?: string }>(route);
      const joined = {
        board_id: boardAllId,
        member_kind: body.member_kind ?? 'user',
        member_id: body.member_id ?? SEED_IDS.ownerUserId,
        mode: 'subscribed',
        notify: 'all',
      };
      members = [...members, joined];
      return json(route, joined, 201);
    }
    return json(route, { items: members });
  });
  await page.route('**/api/v1/boards/*/members/*/*', (route) => {
    if (route.request().method() === 'DELETE') {
      members = [];
      return route.fulfill({ status: 204, body: '' });
    }
    return json(route, members[0] ?? {});
  });
  await page.route('**/api/v1/boards/*/members/*/*/subscription*', (route) => {
    const body = readJsonBody<{ mode?: string; notify?: string }>(route);
    members = members.map((m) => ({
      ...m,
      mode: body.mode ?? m.mode,
      notify: body.notify ?? m.notify,
    }));
    return json(route, members[0] ?? { board_id: boardAllId, member_kind: 'bot', member_id: SEED_IDS.botId, mode: 'digest' });
  });
  await page.route('**/api/v1/addresses*', (route) =>
    json(route, {
      items: [
        { address: '@atlas', kind: 'bot', id: SEED_IDS.botId },
        { address: '@scout', kind: 'bot', id: BOT_SCOUT_ID },
      ],
    }),
  );
}

async function installS48Fixture(page: Page, testid: string): Promise<void> {
  const boardId = SEED_IDS.boardId;
  const topicId = SEED_IDS.topicId;
  const postId = '01J0SEED000000000000PST001';
  const attId = '01J0SEED000000000000ATT001';
  const topicKind = testid === 'board-topic-accept' ? 'question' : 'task';
  let topicState = topicKind === 'question' ? 'open' : 'ready';
  let pinned = false;
  let version = 1;
  let acceptedPostId: string | undefined;
  let posts = [
    {
      id: postId,
      topic_id: topicId,
      board_id: boardId,
      author_kind: 'bot',
      author_id: BOT_SCOUT_ID,
      author_address: '@scout',
      body: 'Found spike on EU shard',
      tainted: true,
      delivery: 'pending_moderation',
      attachments: [
        {
          id: attId,
          sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
          filename: 'trace.log',
          mime_type: 'text/plain',
          size_bytes: 256,
          direction: 'input',
          role: 'input',
          source: 'board',
        },
      ],
    },
  ];

  await page.route('**/api/v1/blobs/presigned-upload*', (route) =>
    route.fulfill({ status: 200, body: '' }),
  );
  await page.route('**/api/v1/blobs/uploads*', (route) => {
    const body = readJsonBody<{ sha256?: string; finalize?: boolean }>(route);
    if (!body.finalize) {
      return json(route, {
        exists: false,
        upload_url: '/api/v1/blobs/presigned-upload',
        upload_method: 'PUT',
      });
    }
    return json(route, { exists: true, sha256: body.sha256 ?? 'abc123' });
  });
  await page.route('**/api/v1/conversations/*/attachments*', (route) => {
    const body = readJsonBody<{ sha256?: string; filename?: string; mime_type?: string; size_bytes?: number }>(route);
    return json(
      route,
      {
        id: '01J0SEED000000000000ATT099',
        sha256: body.sha256 ?? 'abc123',
        filename: body.filename ?? 'note.txt',
        mime_type: body.mime_type ?? 'text/plain',
        size_bytes: body.size_bytes ?? 12,
        direction: 'input',
        role: 'input',
        source: 'board',
      },
      201,
    );
  });
  await page.route('**/api/v1/attachments/*/content*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/plain',
      body: 'trace log contents',
    }),
  );
  await page.route('**/api/v1/addresses*', (route) =>
    json(route, {
      items: [
        { address: '@atlas', kind: 'bot', id: SEED_IDS.botId },
        { address: '@scout', kind: 'bot', id: BOT_SCOUT_ID },
      ],
    }),
  );
  // Broad topic route first; specific sub-routes last (Playwright matches LIFO).
  await page.route(`**/api/v1/boards/${boardId}/topics/${topicId}*`, (route) => {
    if (route.request().method() === 'PATCH') {
      const body = readJsonBody<{ state?: string; accepted_post_id?: string }>(route);
      if (body.state) topicState = body.state;
      if (body.accepted_post_id) acceptedPostId = body.accepted_post_id;
      version += 1;
    }
    return json(route, {
      id: topicId,
      board_id: boardId,
      conversation_id: SEED_IDS.conversationId,
      kind: topicKind,
      title: 'Investigate latency',
      state: topicState,
      pinned,
      accepted_post_id: acceptedPostId,
      version,
    });
  });
  await page.route(`**/api/v1/boards/${boardId}/topics/${topicId}/moderate*`, (route) => {
    const body = readJsonBody<{ action?: string }>(route);
    if (body.action === 'pin') pinned = true;
    if (body.action === 'unpin') pinned = false;
    version += 1;
    return json(route, {
      id: topicId,
      board_id: boardId,
      conversation_id: SEED_IDS.conversationId,
      kind: topicKind,
      title: 'Investigate latency',
      state: topicState,
      pinned,
      accepted_post_id: acceptedPostId,
      version,
    });
  });
  await page.route(`**/api/v1/boards/${boardId}/topics/${topicId}/posts*`, (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ body?: string; reply_to_post_id?: string }>(route);
      const created = {
        id: `01J0SEED000000000000PST00${posts.length + 1}`,
        topic_id: topicId,
        board_id: boardId,
        author_kind: 'user',
        author_id: SEED_IDS.ownerUserId,
        author_address: 'owner@acme.test',
        body: body.body ?? 'Reply posted',
        tainted: false,
        delivery: 'delivered',
        attachments: [],
      };
      posts = [...posts, created];
      return json(route, created, 201);
    }
    return json(route, { items: posts });
  });
  await page.route(`**/api/v1/boards/${boardId}/posts/*/moderate*`, (route) => {
    const body = readJsonBody<{ action?: string }>(route);
    const nextDelivery =
      body.action === 'approve'
        ? 'delivered'
        : body.action === 'hide'
          ? 'hidden'
          : 'delivered';
    posts = posts.map((p) => ({ ...p, delivery: nextDelivery }));
    return json(route, posts[0]);
  });
}

async function installS49Fixture(page: Page): Promise<void> {
  const botId = SEED_IDS.botId;
  const dmId = SEED_IDS.dmId;
  const peerRequestId = '01J0SEED000000000000PRQ001';
  let inboundMode = 'approve_requests';
  let maxInbound = 20;
  let dmStatus = 'open';
  let pendingRequests = [
    {
      id: peerRequestId,
      dm_id: dmId,
      from_address: '@scout',
      to_address: '@atlas',
      to_bot_id: botId,
      channel: 'dm',
      preview: 'Need Q4 numbers',
      status: 'pending',
    },
  ];
  let grants = [
    { id: 'gr_1', bot_id: botId, peer_address: '@ops', scope: 'dm', status: 'approved' },
  ];
  let messages = [
    {
      id: 'msg_1',
      dm_id: dmId,
      from_address: '@scout',
      intent: 'question',
      text: 'Can you share Q4 numbers?',
      delivery: 'delivered',
      tainted: true,
    },
  ];

  await page.route(`**/api/v1/bots/${botId}/dms*`, (route) =>
    json(route, {
      items: [
        {
          id: dmId,
          initiator: { address: '@atlas', bot_id: botId },
          recipient: { address: '@scout', bot_id: BOT_SCOUT_ID },
          status: dmStatus,
          hop: 1,
        },
      ],
    }),
  );
  await page.route(`**/api/v1/bots/${botId}/peer-policy*`, (route) => {
    if (route.request().method() === 'PUT') {
      const body = readJsonBody<{ inbound_mode?: string; max_inbound_per_hour?: number }>(route);
      if (body.inbound_mode) inboundMode = body.inbound_mode;
      if (typeof body.max_inbound_per_hour === 'number') maxInbound = body.max_inbound_per_hour;
    }
    return json(route, {
      bot_id: botId,
      inbound_mode: inboundMode,
      max_inbound_per_hour: maxInbound,
      grants,
      version: 1,
    });
  });
  await page.route(`**/api/v1/bots/${botId}/peer-requests*`, (route) =>
    json(route, { items: pendingRequests }),
  );
  await page.route(`**/api/v1/bots/${botId}/peer-grants/*`, (route) => {
    if (route.request().method() === 'DELETE') {
      grants = [];
      return route.fulfill({ status: 204, body: '' });
    }
    return json(route, {});
  });
  await page.route(`**/api/v1/bots/${botId}`, (route) =>
    json(route, {
      id: botId,
      name: 'Atlas',
      handle: 'atlas',
      address: '@atlas',
      peer_card: 'Operations assistant',
      timezone: 'America/New_York',
    }),
  );
  await page.route('**/api/v1/peer-requests/*/decision*', (route) => {
    const body = readJsonBody<{ decision?: string }>(route);
    pendingRequests = [];
    return json(route, {
      id: peerRequestId,
      dm_id: dmId,
      from_address: '@scout',
      to_bot_id: botId,
      channel: 'dm',
      status: body.decision === 'deny' || body.decision === 'block' ? 'denied' : 'approved',
      decision: body.decision ?? 'allow_once',
    });
  });
  await page.route('**/api/v1/addresses/resolve*', (route) =>
    json(route, { address: '@scout', kind: 'bot', id: BOT_SCOUT_ID }),
  );
  await page.route(`**/api/v1/dms/${dmId}/messages*`, (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ text?: string; intent?: string }>(route);
      const next = {
        id: `msg_${messages.length + 1}`,
        dm_id: dmId,
        from_address: 'owner@acme.test',
        intent: body.intent ?? 'result',
        text: body.text ?? 'Go ahead',
        delivery: 'delivered',
        tainted: false,
      };
      messages = [...messages, next];
      return json(route, next, 201);
    }
    return json(route, { items: messages });
  });
  await page.route(`**/api/v1/dms/${dmId}/close*`, (route) => {
    dmStatus = 'closed';
    return json(route, {
      id: dmId,
      initiator: { address: '@atlas', bot_id: botId },
      recipient: { address: '@scout', bot_id: BOT_SCOUT_ID },
      status: 'closed',
    });
  });
  await page.route('**/api/v1/dms', (route) => {
    if (route.request().method() === 'POST') {
      return json(
        route,
        {
          dm: {
            id: '01J0SEED000000000000DMC002',
            initiator: { address: '@atlas', bot_id: botId },
            recipient: { address: '@scout', bot_id: BOT_SCOUT_ID },
            status: 'pending_approval',
          },
          delivery: 'pending_approval',
        },
        201,
      );
    }
    return json(route, { items: [] });
  });
}

async function installS50Fixture(page: Page): Promise<void> {
  const botId = SEED_IDS.botId;
  let kvEntries: Array<{
    namespace: string;
    key: string;
    value: unknown;
    value_type: string;
    version: number;
    pinned: boolean;
    tainted: boolean;
  }> = [
    {
      namespace: 'bot',
      key: 'report.last_sent',
      value: '2026-12-01',
      value_type: 'string',
      version: 1,
      pinned: false,
      tainted: true,
    },
  ];
  let events = [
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
  ];

  // Broad collection routes first; specific sub-routes last (Playwright matches LIFO).
  await page.route(`**/api/v1/bots/${botId}/kv*`, (route) =>
    json(route, { items: kvEntries }),
  );
  await page.route(`**/api/v1/bots/${botId}/kv/*`, (route) => {
    const method = route.request().method();
    const key = decodeURIComponent(new URL(route.request().url()).pathname.split('/').pop() ?? 'report.last_sent');
    if (method === 'DELETE') {
      kvEntries = kvEntries.filter((e) => e.key !== key);
      return route.fulfill({ status: 204, body: '' });
    }
    if (method === 'PUT') {
      const body = readJsonBody<{ value?: unknown; value_type?: string; pinned?: boolean }>(route);
      const existing = kvEntries.find((e) => e.key === key);
      const updated = {
        namespace: 'bot',
        key,
        value: body.value ?? existing?.value ?? 'updated',
        value_type: body.value_type ?? existing?.value_type ?? 'string',
        version: (existing?.version ?? 0) + 1,
        pinned: typeof body.pinned === 'boolean' ? body.pinned : (existing?.pinned ?? false),
        tainted: false,
      };
      kvEntries = existing
        ? kvEntries.map((e) => (e.key === key ? updated : e))
        : [...kvEntries, updated];
      return json(route, updated);
    }
    return json(route, kvEntries.find((e) => e.key === key) ?? kvEntries[0] ?? {});
  });
  await page.route(`**/api/v1/bots/${botId}`, (route) =>
    json(route, { id: botId, name: 'Atlas', handle: 'atlas', address: '@atlas' }),
  );
  await page.route('**/api/v1/kv*', (route) =>
    json(route, {
      items: [
        {
          namespace: 'account',
          key: 'org.fiscal_start',
          value: '2026-01-01',
          value_type: 'string',
          version: 1,
          pinned: true,
          tainted: false,
        },
      ],
    }),
  );
  await page.route('**/api/v1/calendar/now*', (route) =>
    json(route, {
      now: '2026-12-13T15:00:00Z',
      timezone: 'America/New_York',
      timezone_source: 'bot',
      utc_offset: '-05:00',
      local_date: '2026-12-13',
      local_time: '10:00',
      day_of_week: 'Sunday',
    }),
  );
  await page.route('**/api/v1/calendar/events*', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ kind?: string; title?: string; starts_at?: string; notes?: string }>(route);
      const created = {
        id: `ev_${events.length + 1}`,
        kind: body.kind ?? 'reminder',
        title: body.title ?? 'Board review',
        notes: body.notes ?? '',
        starts_at: body.starts_at ?? '2026-12-13T18:00:00Z',
        timezone: 'America/New_York',
        status: 'scheduled',
        source: 'user',
        version: 1,
      };
      events = [...events, created];
      return json(route, created, 201);
    }
    return json(route, { items: events });
  });
  await page.route('**/api/v1/calendar/events/*/cancel', (route) => {
    events = events.map((ev) => ({
      ...ev,
      status: 'cancelled',
      version: ev.version + 1,
    }));
    return json(route, events[0] ?? { id: 'ev_1', status: 'cancelled' });
  });
  await page.route('**/api/v1/calendar/events/*', (route) => {
    const method = route.request().method();
    if (method === 'DELETE') {
      events = events.map((ev) => ({ ...ev, status: 'cancelled' }));
      return route.fulfill({ status: 204, body: '' });
    }
    if (method === 'PATCH') {
      const body = readJsonBody<{ title?: string; notes?: string }>(route);
      events = events.map((ev) => ({
        ...ev,
        title: body.title ?? ev.title,
        notes: body.notes ?? ev.notes,
        version: ev.version + 1,
      }));
      return json(route, events[0]);
    }
    return json(route, events[0] ?? {});
  });
}

async function installS51Fixture(page: Page, testid: string): Promise<void> {
  const runId = SEED_IDS.runId;
  const botId = SEED_IDS.botId;
  const transferId = '01J0SEED000000000000TRF001';
  const attId = '01J0SEED000000000000ATT001';
  const routineId = SEED_IDS.routineId;
  const fireId = SEED_IDS.fireId;

  let transfers =
    testid === 'run-transfer-cancel'
      ? [
          {
            id: transferId,
            run_id: runId,
            source_device_id: 'host',
            target_device_id: SEED_IDS.deviceId,
            mode: 'checkpoint',
            status: 'parked',
            from_fence: 4,
            to_fence: 5,
            prompt_pack_sha: 'packsha1234567890',
          },
        ]
      : [];
  let attachments = [
    {
      id: attId,
      sha256: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
      filename: 'input.csv',
      mime_type: 'text/csv',
      size_bytes: 512,
      direction: 'input',
      role: 'input',
      source: 'user',
      tainted: false,
    },
  ];
  let standingAttachments = [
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
  ];

  await page.route('**/api/v1/blobs/presigned-upload*', (route) =>
    route.fulfill({ status: 200, body: '' }),
  );
  await page.route('**/api/v1/blobs/uploads*', (route) => {
    const body = readJsonBody<{ sha256?: string; finalize?: boolean }>(route);
    if (!body.finalize) {
      return json(route, {
        exists: false,
        upload_url: '/api/v1/blobs/presigned-upload',
        upload_method: 'PUT',
      });
    }
    return json(route, { exists: true, sha256: body.sha256 ?? 'abc123' });
  });
  // Broad collection routes first; specific sub-routes last (Playwright matches LIFO).
  await page.route(`**/api/v1/runs/${runId}/transfers*`, (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ target_device_id?: string; mode?: string }>(route);
      const created = {
        id: transferId,
        run_id: runId,
        source_device_id: 'host',
        target_device_id: body.target_device_id ?? SEED_IDS.deviceId,
        mode: body.mode ?? 'checkpoint',
        status: 'resumed',
        from_fence: 4,
        to_fence: 5,
        prompt_pack_sha: 'packsha1234567890',
      };
      transfers = [created];
      return json(route, created, 201);
    }
    return json(route, { items: transfers });
  });
  await page.route('**/api/v1/transfers/*/cancel*', (route) => {
    transfers = transfers.map((t) => ({ ...t, status: 'cancelled' }));
    return json(route, transfers[0] ?? { id: transferId, status: 'cancelled' });
  });
  await page.route(`**/api/v1/bots/${botId}/transfers*`, (route) =>
    json(route, { batch_id: 'batch_1', items: [] }, 202),
  );
  await page.route(`**/api/v1/runs/${runId}/task-name*`, (route) => {
    const body = readJsonBody<{ task_name?: string }>(route);
    return json(route, {
      bot_id: botId,
      task_slug: 'weekly-report',
      task_name: body.task_name ?? 'Weekly Report',
      address: '@atlas/weekly-report',
      kind: 'run',
    });
  });
  await page.route(`**/api/v1/runs/${runId}/attachments*`, (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<{ sha256?: string; filename?: string; mime_type?: string; size_bytes?: number }>(route);
      const created = {
        id: '01J0SEED000000000000ATT002',
        sha256: body.sha256 ?? 'abc123',
        filename: body.filename ?? 'report.csv',
        mime_type: body.mime_type ?? 'text/csv',
        size_bytes: body.size_bytes ?? 12,
        direction: 'input',
        role: 'input',
        source: 'user',
        tainted: false,
      };
      attachments = [...attachments, created];
      return json(route, created, 201);
    }
    return json(route, { items: attachments });
  });
  await page.route(`**/api/v1/runs/${runId}`, (route) =>
    json(route, { id: runId, bot_id: botId, status: 'running' }),
  );
  await page.route('**/api/v1/attachments/*', (route) => {
    if (route.request().method() === 'DELETE') {
      attachments = [];
      return route.fulfill({ status: 204, body: '' });
    }
    return json(route, attachments[0] ?? {});
  });
  await page.route('**/api/v1/attachments/*/content*', (route) =>
    route.fulfill({ status: 200, contentType: 'text/csv', body: 'col1,col2\n1,2\n' }),
  );
  await page.route(`**/api/v1/routines/${routineId}/runs/${fireId}/output*`, (route) =>
    json(route, {
      routine_id: routineId,
      fire_id: fireId,
      run_id: runId,
      sentinel: 'none',
      summary: 'Generated daily KPI summary cleanly.',
      delivered_to: [{ kind: 'board', id: SEED_IDS.boardId }],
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
    }),
  );
  await page.route(`**/api/v1/routines/${routineId}/attachments*`, (route) => {
    if (route.request().method() === 'PUT') {
      const body = readJsonBody<{ items?: Array<Record<string, unknown>> }>(route);
      if (Array.isArray(body.items)) {
        standingAttachments = body.items.map((item, idx) => ({
          id: `01J0SEED000000000000ATT02${idx}`,
          sha256: String(item.sha256 ?? 'abc123'),
          filename: String(item.filename ?? 'standing.pdf'),
          mime_type: String(item.mime_type ?? 'application/pdf'),
          size_bytes: Number(item.size_bytes ?? 64),
          direction: 'input',
          role: 'input',
          source: 'routine_context',
          standing: true,
        }));
      }
      return json(route, { items: standingAttachments });
    }
    return json(route, { items: standingAttachments });
  });
}

async function installS52Fixture(page: Page): Promise<void> {
  const orgs: Array<Record<string, unknown>> = [
    {
      id: '01J0000000000000000000ACME',
      slug: 'acme',
      name: 'Acme Corp',
      kind: 'org',
      plan_id: 'pro',
      plan_name: 'Pro',
      max_seats: 25,
      member_count: 4,
      bot_count: 4,
      policy_rule_count: 2,
      cloud_inference_enabled: true,
      allow_personal_byok: true,
      created_at: NOW_ISO,
    },
    {
      id: '01J0000000000000000000GLOB',
      slug: 'globex',
      name: 'Globex Personal',
      kind: 'personal',
      plan_id: 'free',
      plan_name: 'Free',
      max_seats: 1,
      member_count: 1,
      bot_count: 1,
      policy_rule_count: 0,
      cloud_inference_enabled: true,
      allow_personal_byok: true,
      created_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/platform/plans**', (route) =>
    json(route, {
      items: [
        { id: 'free', slug: 'free', display_name: 'Free', kind: 'personal', tier: 'free', price_cents: 0, currency: 'USD', billing_interval: 'month', status: 'active', is_default: true, is_public: true, quotas: { max_bots: 1, max_seats: 1, max_companions: 1, max_always_on: 0, computer_hours_per_mo: 10, max_routines_per_bot: 5, monthly_token_limit: 500000, monthly_spend_limit_usd: 5, inference_credit_usd: 5, storage_gb: 5, allowed_sizes: ['small'], allowed_providers: ['docker'], hugo_inference_enabled: true, cloud_inference_models: ['hugo/fast'] } },
        { id: 'pro', slug: 'pro', display_name: 'Pro', kind: 'org', tier: 'pro', price_cents: 2900, currency: 'USD', billing_interval: 'month', status: 'active', is_default: false, is_public: true, quotas: { max_bots: 10, max_seats: 25, max_companions: 5, max_always_on: 2, computer_hours_per_mo: 100, max_routines_per_bot: 50, monthly_token_limit: 5000000, monthly_spend_limit_usd: 50, inference_credit_usd: 50, storage_gb: 50, allowed_sizes: ['small', 'standard'], allowed_providers: ['docker', 'e2b'], hugo_inference_enabled: true, cloud_inference_models: ['hugo/fast', 'hugo/pro'] } },
      ],
    }),
  );
  await page.route('**/api/v1/platform/orgs**', (route) => {
    if (route.request().method() === 'POST') {
      const body = readJsonBody<Record<string, unknown>>(route);
      const created = {
        id: '01J0000000000000000NEWORG1',
        slug: String(body.slug ?? 'new-org'),
        name: String(body.name ?? 'New Org'),
        kind: String(body.kind ?? 'org'),
        plan_id: String(body.plan_id ?? 'pro'),
        plan_name: 'Pro',
        max_seats: 25,
        member_count: 1,
        bot_count: 0,
        policy_rule_count: 0,
        cloud_inference_enabled: body.cloud_inference_enabled !== false,
        allow_personal_byok: body.allow_personal_byok !== false,
        created_at: NOW_ISO,
      };
      orgs.push(created);
      return json(route, created, 201);
    }
    if (route.request().method() === 'PATCH') {
      const body = readJsonBody<Record<string, unknown>>(route);
      const updated = { ...orgs[0], ...body };
      orgs[0] = updated;
      return json(route, updated);
    }
    return json(route, { items: orgs });
  });
}

async function installS53Fixture(page: Page): Promise<void> {
  const events = [
    {
      id: '01J0000000000000000PLATAUD1',
      at: NOW_ISO,
      actor: 'operator@hugo.test',
      action: 'platform.org.updated',
      resource_type: 'account',
      resource_id: '01J0000000000000000000ACME',
      outcome: 'allow',
      summary: 'Updated organization Acme Corp',
      metadata: { plan_id: 'pro' },
      hash: 'sha256:abc123',
      prev_hash: 'sha256:000000',
    },
  ];
  await page.route('**/api/v1/platform/audit/export**', (route) => {
    if (route.request().url().includes('format=json')) {
      return json(route, { items: events, count: events.length });
    }
    return route.fulfill({
      status: 200,
      contentType: 'text/csv',
      body: 'id,action\n01J0000000000000000PLATAUD1,platform.org.updated\n',
    });
  });
  await page.route('**/api/v1/platform/audit**', (route) =>
    json(route, { items: events }),
  );
  await page.route('**/api/v1/audit**', (route) =>
    json(route, { items: events }),
  );
}

async function installS54Fixture(page: Page): Promise<void> {
  let keys = [
    {
      id: '01J0000000000000000TBK0001',
      account_id: '01J0000000000000000000ACME',
      provider: 'openai',
      provider_display_name: 'OpenAI',
      label: 'Acme OpenAI Key',
      fingerprint: 'sha256:tbk1',
      status: 'active',
      routing_plane: 'direct_provider',
      created_at: NOW_ISO,
      version: 1,
    },
  ];
  let config: Record<string, unknown> = {
    account_id: '01J0000000000000000000ACME',
    account_name: 'Acme Corp',
    account_kind: 'org',
    cloud_inference_enabled: true,
    allow_personal_byok: true,
    plan_cloud_inference_enabled: true,
    plan_cloud_inference_models: ['hugo/fast', 'hugo/pro'],
    team_token_enabled: true,
    team_byok_enabled: true,
    monthly_budget_micros: 250000000,
    monthly_spend_micros: 12000000,
    remaining_budget_micros: 238000000,
    enabled_models: ['cloud:hugo/fast'],
    version: 1,
    byok_keys: keys,
    available_catalog_models: [
      {
        model_ref: 'cloud:hugo/fast',
        display_name: 'HuGo Fast',
        provider: 'openai',
        provider_display_name: 'OpenAI',
        tier: 'hugo_inference',
        routing_plane: 'cloud_bifrost',
        enabled: true,
      },
      {
        model_ref: 'cloud:hugo/pro',
        display_name: 'HuGo Pro',
        provider: 'anthropic',
        provider_display_name: 'Anthropic',
        tier: 'hugo_inference',
        routing_plane: 'cloud_bifrost',
        enabled: false,
      },
    ],
  };
  await page.route('**/api/v1/team/inference/byok-keys**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/rotate') && method === 'POST') {
      keys = keys.map((k) => ({ ...k, version: k.version + 1, fingerprint: 'sha256:tbk2' }));
      config = { ...config, byok_keys: keys };
      return json(route, keys[0]);
    }
    if (method === 'DELETE') {
      keys = keys.map((k) => ({ ...k, status: 'revoked' }));
      config = { ...config, byok_keys: keys };
      return json(route, keys[0]);
    }
    if (method === 'POST') {
      const body = readJsonBody<Record<string, unknown>>(route);
      const created = {
        id: '01J0000000000000000TBK0002',
        account_id: '01J0000000000000000000ACME',
        provider: String(body.provider ?? 'openai'),
        provider_display_name: 'OpenAI',
        label: String(body.label ?? 'New Team Key'),
        fingerprint: 'sha256:tbknew',
        status: 'active',
        routing_plane: 'direct_provider',
        created_at: NOW_ISO,
        version: 1,
      };
      keys = [...keys, created];
      config = { ...config, byok_keys: keys };
      return json(route, created, 201);
    }
    return json(route, { items: keys });
  });
  await page.route('**/api/v1/team/inference**', (route) => {
    if (route.request().method() === 'PUT') {
      const body = readJsonBody<Record<string, unknown>>(route);
      config = { ...config, ...body, byok_keys: keys, version: Number(config.version ?? 1) + 1 };
      return json(route, config);
    }
    return json(route, { ...config, byok_keys: keys });
  });
}

async function installS55Fixture(page: Page): Promise<void> {
  let keys = [
    { id: '01J0000000000000000UBK0001', account_id: '01J0000000000000000000ACME', user_id: '01J00000000000000000ACME01', provider: 'openai', provider_display_name: 'OpenAI', label: 'My OpenAI Key', fingerprint: 'sha256:ubk1', status: 'active', routing_plane: 'direct_provider', created_at: NOW_ISO, version: 1 },
  ];
  let models = [
    { id: '01J0000000000000000UBM0001', account_id: '01J0000000000000000000ACME', user_id: '01J00000000000000000ACME01', key_id: '01J0000000000000000UBK0001', key_label: 'My OpenAI Key', provider: 'openai', provider_display_name: 'OpenAI', model_id: 'gpt-4.1', display_name: 'My GPT-4.1', model_ref: 'personal_byok:openai/gpt-4.1', enabled: true, routing_plane: 'direct_provider', created_at: NOW_ISO, updated_at: NOW_ISO },
  ];
  await page.route('**/api/v1/me/available-models**', (route) =>
    json(route, {
      account_id: '01J0000000000000000000ACME',
      account_name: 'Acme Corp',
      account_kind: 'org',
      cloud_inference_enabled: true,
      personal_tokens_allowed: true,
      hugo_inference: [{ model_ref: 'cloud:hugo/fast', display_name: 'HuGo Fast', provider: 'openai', provider_display_name: 'OpenAI', tier: 'hugo_inference', routing_plane: 'cloud_bifrost', enabled: true }],
      team_org: [],
      personal_byok: models.filter((m) => m.enabled).map((m) => ({ model_ref: m.model_ref, display_name: m.display_name, provider: m.provider, provider_display_name: m.provider_display_name, tier: 'personal_byok', routing_plane: 'direct_provider', enabled: true })),
    }),
  );
  await page.route('**/api/v1/me/byok/keys**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/rotate') && method === 'POST') {
      keys = keys.map((k) => ({ ...k, version: k.version + 1, fingerprint: 'sha256:ubk2' }));
      return json(route, keys[0]);
    }
    if (method === 'DELETE') {
      keys = keys.map((k) => ({ ...k, status: 'revoked' }));
      return json(route, keys[0]);
    }
    if (method === 'POST') {
      const body = readJsonBody<Record<string, unknown>>(route);
      const created = { id: '01J0000000000000000UBK0002', account_id: '01J0000000000000000000ACME', user_id: '01J00000000000000000ACME01', provider: String(body.provider ?? 'openai'), provider_display_name: 'OpenAI', label: String(body.label ?? 'Added Personal Key'), fingerprint: 'sha256:ubknew', status: 'active', routing_plane: 'direct_provider', created_at: NOW_ISO, version: 1 };
      keys = [...keys, created];
      return json(route, created, 201);
    }
    return json(route, { items: keys });
  });
  await page.route('**/api/v1/me/byok/models**', (route) => {
    const method = route.request().method();
    if (method === 'POST') {
      const body = readJsonBody<Record<string, unknown>>(route);
      const created = { id: '01J0000000000000000UBM0002', account_id: '01J0000000000000000000ACME', user_id: '01J00000000000000000ACME01', key_id: String(body.key_id ?? keys[0]?.id ?? '01J0000000000000000UBK0001'), key_label: 'My OpenAI Key', provider: 'openai', provider_display_name: 'OpenAI', model_id: String(body.model_id ?? 'gpt-4o'), display_name: String(body.display_name ?? 'My GPT-4o'), model_ref: `personal_byok:openai/${String(body.model_id ?? 'gpt-4o')}`, enabled: true, routing_plane: 'direct_provider', created_at: NOW_ISO, updated_at: NOW_ISO };
      models = [...models, created];
      return json(route, created, 201);
    }
    if (method === 'PATCH') {
      const body = readJsonBody<Record<string, unknown>>(route);
      models = models.map((m) => ({ ...m, enabled: typeof body.enabled === 'boolean' ? body.enabled : !m.enabled }));
      return json(route, models[0]);
    }
    if (method === 'DELETE') {
      models = [];
      return route.fulfill({ status: 204, body: '' });
    }
    return json(route, { items: models });
  });
}

async function installS56Fixture(page: Page): Promise<void> {
  await installS43Fixture(page);
  let plans: Array<Record<string, unknown>> = [
    {
      id: 'pro',
      slug: 'pro',
      display_name: 'Pro Plan',
      description: 'Pro subscription tier',
      kind: 'org',
      tier: 'pro',
      price_cents: 2900,
      currency: 'USD',
      billing_interval: 'month',
      status: 'active',
      is_default: false,
      is_public: true,
      assigned_account_count: 2,
      quotas: {
        max_bots: 10,
        max_seats: 25,
        max_companions: 5,
        max_always_on: 2,
        computer_hours_per_mo: 100,
        max_routines_per_bot: 50,
        monthly_token_limit: 5000000,
        monthly_spend_limit_usd: 50,
        inference_credit_usd: 50,
        storage_gb: 50,
        allowed_sizes: ['small', 'standard'],
        allowed_providers: ['docker', 'e2b'],
        hugo_inference_enabled: true,
        cloud_inference_models: ['hugo/fast', 'hugo/pro'],
      },
      created_at: NOW_ISO,
      updated_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/platform/plans**', (route) => {
    const method = route.request().method();
    if (method === 'POST') {
      const body = readJsonBody<Record<string, unknown>>(route);
      const created = { ...plans[0], id: String(body.slug ?? 'custom'), slug: String(body.slug ?? 'custom'), display_name: String(body.display_name ?? 'Custom Plan'), ...body };
      plans = [...plans, created];
      return json(route, created, 201);
    }
    if (method === 'PATCH') {
      const body = readJsonBody<Record<string, unknown>>(route);
      plans = plans.map((p) => ({ ...p, ...body }));
      return json(route, plans[0]);
    }
    return json(route, { items: plans });
  });
}

async function installS57Fixture(page: Page): Promise<void> {
  await installS52Fixture(page);
  let users: Array<Record<string, unknown>> = [
    {
      id: '01J00000000000000000ACME01',
      email: 'owner@acme.test',
      display_name: 'Acme Owner',
      status: 'active',
      membership_type: 'member',
      primary_account_id: '01J0000000000000000000ACME',
      primary_account_name: 'Acme Corp',
      primary_account_kind: 'org',
      primary_role: 'owner',
      memberships: [{ account_id: '01J0000000000000000000ACME', account_name: 'Acme Corp', account_slug: 'acme', account_kind: 'org', role: 'owner' }],
      created_at: NOW_ISO,
    },
    {
      id: '01J00000000000000000GLOB01',
      email: 'solo@globex.test',
      display_name: 'Solo Builder',
      status: 'active',
      membership_type: 'individual',
      primary_account_id: '01J0000000000000000000GLOB',
      primary_account_name: 'Globex Personal',
      primary_account_kind: 'personal',
      primary_role: 'owner',
      memberships: [{ account_id: '01J0000000000000000000GLOB', account_name: 'Globex Personal', account_slug: 'globex', account_kind: 'personal', role: 'owner' }],
      created_at: NOW_ISO,
    },
  ];
  await page.route('**/api/v1/platform/users**', (route) => {
    const url = route.request().url();
    const method = route.request().method();
    if (url.includes('/membership') && method === 'PUT') {
      const body = readJsonBody<{ membership_type?: string; account_id?: string; role?: string }>(route);
      const isInd = body.membership_type === 'individual';
      users = users.map((u) =>
        url.includes(String(u.id))
          ? { ...u, membership_type: isInd ? 'individual' : 'member', primary_account_kind: isInd ? 'personal' : 'org', primary_role: isInd ? 'owner' : (body.role ?? 'member') }
          : u,
      );
      return json(route, users[0]);
    }
    if (method === 'POST') {
      const body = readJsonBody<Record<string, unknown>>(route);
      const created = { ...users[1], id: '01J0000000000000000NEWUSR1', email: String(body.email ?? 'new@example.test'), display_name: String(body.display_name ?? 'New User') };
      users = [...users, created];
      return json(route, created, 201);
    }
    if (method === 'PATCH') {
      const body = readJsonBody<Record<string, unknown>>(route);
      users = users.map((u) => (url.includes(String(u.id)) ? { ...u, ...body } : u));
      return json(route, users[0]);
    }
    return json(route, { items: users });
  });
}
