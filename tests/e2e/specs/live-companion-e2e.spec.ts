import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type APIRequestContext, type Page } from '@playwright/test';

const LIVE_ENABLED = process.env.HUGO_LIVE_COMPANION_E2E === '1';

const BASE_URL = (
  process.env.PLAYWRIGHT_BASE_URL?.trim() ||
  process.env.HUGO_BASE_URL?.trim() ||
  'https://hugoai.smldev.net'
).replace(/\/+$/, '');

const ARTIFACTS_DIR = path.resolve(
  process.env.HUGO_E2E_ARTIFACTS_DIR?.trim() || 'artifacts/live-companion-e2e',
);
const USER_EMAIL =
  process.env.HUGO_E2E_USER_EMAIL?.trim() || 'live-companion-e2e@hugoai.smldev.net';
const USER_PASSWORD = process.env.HUGO_E2E_USER_PASSWORD?.trim() || '';
const USER_TOKEN_ENV = process.env.HUGO_E2E_USER_TOKEN?.trim() || '';
const COMPANION_NAME =
  process.env.HUGO_E2E_COMPANION_NAME?.trim() || 'Live VM Companion';
const COMPANION_DEVICE_ID =
  process.env.HUGO_E2E_COMPANION_DEVICE_ID?.trim() || '';
const BOT_NAME =
  process.env.HUGO_E2E_BOT_NAME?.trim() || 'Muse Companion Validator';
const WORKSPACE_DIR = process.env.HUGO_E2E_WORKSPACE_DIR?.trim() || '';

const UNRESOLVED_PATTERNS: RegExp[] = [
  /<no value>/i,
  /\{\{[^{}]+\}\}/,
  /\{(?:bot_name|display_name|user_name|owner_name|org_name|account_name|companion_name|routing_mode|current_time)\}/i,
];

interface EvidenceState {
  base_url: string;
  user_email: string;
  account_id: string;
  account_kind: string;
  membership_type: string;
  companion_device_id: string;
  companion_name: string;
  bot_id: string;
  bot_name: string;
  conversation_id: string;
  task_run_ids: string[];
  auto_selected_models: string[];
  checks: {
    ui_companion_connected: boolean;
    ui_devices_verified: boolean;
    prompt_identity_interpolated: boolean;
    task1_validated: boolean;
    task2_validated: boolean;
    history_persisted: boolean;
    billing_metered: boolean;
  };
  billing: {
    usage_event_count: number;
    total_tokens: number;
    billed_micros: number;
    jev_decision_dip_found: boolean;
    jev_dip_count: number;
    starting_balance_micros?: number;
    ending_balance_micros?: number;
  };
  screenshots: string[];
  task1_excerpt: string;
  task2_excerpt: string;
}

const evidence: EvidenceState = {
  base_url: BASE_URL,
  user_email: USER_EMAIL,
  account_id: '',
  account_kind: '',
  membership_type: '',
  companion_device_id: COMPANION_DEVICE_ID,
  companion_name: COMPANION_NAME,
  bot_id: '',
  bot_name: BOT_NAME,
  conversation_id: '',
  task_run_ids: [],
  auto_selected_models: [],
  checks: {
    ui_companion_connected: false,
    ui_devices_verified: false,
    prompt_identity_interpolated: false,
    task1_validated: false,
    task2_validated: false,
    history_persisted: false,
    billing_metered: false,
  },
  billing: {
    usage_event_count: 0,
    total_tokens: 0,
    billed_micros: 0,
    jev_decision_dip_found: false,
    jev_dip_count: 0,
  },
  screenshots: [],
  task1_excerpt: '',
  task2_excerpt: '',
};

let accessToken = USER_TOKEN_ENV;

function ensureArtifactsDir(): void {
  fs.mkdirSync(ARTIFACTS_DIR, { recursive: true });
}

function writeArtifactJSON(filename: string, data: unknown): string {
  ensureArtifactsDir();
  const target = path.join(ARTIFACTS_DIR, filename);
  fs.writeFileSync(target, JSON.stringify(data, null, 2) + '\n', 'utf8');
  return target;
}

function assertNoTemplateLeaks(
  text: string,
  contextLabel: string,
  forbiddenIds: string[] = [],
): void {
  for (const pattern of UNRESOLVED_PATTERNS) {
    const match = pattern.exec(text);
    expect(
      match,
      `${contextLabel} leaked unresolved template token: ${match?.[0] ?? ''}`,
    ).toBeNull();
  }
  for (const rawId of forbiddenIds) {
    const trimmed = rawId.trim();
    if (!trimmed) continue;
    expect(
      text,
      `${contextLabel} leaked raw internal ULID ${trimmed}`,
    ).not.toContain(trimmed);
  }
}

function authHeaders(token: string, extra: Record<string, string> = {}): Record<string, string> {
  return {
    Authorization: `Bearer ${token}`,
    'Content-Type': 'application/json',
    ...extra,
  };
}

async function resolveBearerToken(request: APIRequestContext): Promise<string> {
  if (accessToken) {
    return accessToken;
  }
  if (!USER_PASSWORD) {
    throw new Error(
      'HUGO_E2E_USER_PASSWORD or HUGO_E2E_USER_TOKEN must be set for live companion E2E.',
    );
  }
  const resp = await request.post(`${BASE_URL}/api/v1/auth/password/login`, {
    data: { identifier: USER_EMAIL, password: USER_PASSWORD },
  });
  expect(
    resp.ok(),
    `password login for ${USER_EMAIL} failed with HTTP ${resp.status()}: ${await resp.text()}`,
  ).toBe(true);
  const body = (await resp.json()) as {
    access_token?: string;
    chooser_ticket?: string;
    accounts?: Array<{ account_id?: string; id?: string; kind?: string }>;
  };
  if (body.access_token) {
    accessToken = body.access_token;
    return accessToken;
  }
  // Handle 202 account chooser via POST /api/v1/auth/choose-account.
  const personal =
    body.accounts?.find((a) => a.kind === 'personal') ?? body.accounts?.[0];
  const chosenAccountId = personal?.account_id || personal?.id;
  if (chosenAccountId && body.chooser_ticket) {
    const pick = await request.post(`${BASE_URL}/api/v1/auth/choose-account`, {
      data: {
        chooser_ticket: body.chooser_ticket,
        account_id: chosenAccountId,
      },
    });
    expect(pick.ok(), `choose-account failed: HTTP ${pick.status()}`).toBe(true);
    const picked = (await pick.json()) as { access_token?: string };
    if (picked.access_token) {
      accessToken = picked.access_token;
      return accessToken;
    }
  }
  throw new Error('Could not obtain access_token from /api/v1/auth/password/login');
}

async function attachApiAuth(page: Page, token: string): Promise<void> {
  const origin = new URL(BASE_URL).origin;
  await page.route(`${origin}/api/**`, async (route) => {
    const url = route.request().url();
    if (url.endsWith('/api/v1/auth/refresh')) {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          access_token: token,
          token_type: 'Bearer',
          expires_in: 900,
        }),
      });
      return;
    }
    const headers = {
      ...route.request().headers(),
      authorization: `Bearer ${token}`,
    };
    await route.continue({ headers });
  });
}

async function signInViaUI(page: Page, token: string): Promise<void> {
  if (USER_PASSWORD) {
    await page.goto(`${BASE_URL}/login`, { waitUntil: 'domcontentloaded' });
    const idInput = page.getByTestId('login-identifier-input');
    const pwInput = page.getByTestId('login-password-input');
    const submitBtn = page.getByTestId('login-password-submit');
    const hasLoginForm = await idInput
      .waitFor({ state: 'visible', timeout: 10_000 })
      .then(() => true)
      .catch(() => false);
    if (hasLoginForm) {
      await idInput.fill(USER_EMAIL);
      await pwInput.fill(USER_PASSWORD);
      await submitBtn.click();

      const chooser = page.getByTestId('login-account-chooser');
      const outcome = await Promise.race([
        chooser.waitFor({ state: 'visible', timeout: 20_000 }).then(() => 'chooser' as const),
        page
          .waitForURL((url) => !url.pathname.startsWith('/login'), { timeout: 20_000 })
          .then(() => 'navigated' as const),
      ]);
      if (outcome === 'chooser') {
        const picks = page.getByTestId('login-account-pick');
        await picks.first().waitFor({ state: 'visible', timeout: 10_000 });
        await picks.first().click();
        await page.waitForURL((url) => !url.pathname.startsWith('/login'), {
          timeout: 20_000,
        });
      }
      return;
    }
  }
  await attachApiAuth(page, token);
  await page.goto(`${BASE_URL}/`, { waitUntil: 'domcontentloaded' });
}

function readWorkspaceFixture(): { serviceConfig: string; metricsJson: string } {
  const defaultServiceConfig = [
    'service: hugo-companion-service',
    'region: us-central1',
    'slo_availability_pct: 99.95',
    'max_concurrent_tasks: 12',
    'routing_mode: auto',
  ].join('\n');
  const defaultMetricsJson = JSON.stringify(
    {
      window_requests: 1200,
      failed_requests: 3,
      stage_latency_ms: { parse: 145, inference: 280, persist: 75 },
    },
    null,
    2,
  );
  if (!WORKSPACE_DIR) {
    return {
      serviceConfig: defaultServiceConfig,
      metricsJson: defaultMetricsJson,
    };
  }
  const cfgPath = path.join(WORKSPACE_DIR, 'service-config.yaml');
  const metPath = path.join(WORKSPACE_DIR, 'metrics.json');
  return {
    serviceConfig: fs.existsSync(cfgPath)
      ? fs.readFileSync(cfgPath, 'utf8')
      : defaultServiceConfig,
    metricsJson: fs.existsSync(metPath)
      ? fs.readFileSync(metPath, 'utf8')
      : defaultMetricsJson,
  };
}

interface ConversationMessageItem {
  id?: string;
  kind?: string;
  role?: string;
  title?: string;
  text?: string;
  content?: string;
  created_at?: string;
  blocks?: Array<{ kind?: string; type?: string; text?: string }>;
}

function getMessageRole(msg: ConversationMessageItem): string {
  return String(msg.role || msg.kind || '').trim().toLowerCase();
}

function extractMessageText(msg: ConversationMessageItem): string {
  if (typeof msg.text === 'string' && msg.text.trim()) {
    return msg.text.trim();
  }
  if (typeof msg.title === 'string' && msg.title.trim()) {
    return msg.title.trim();
  }
  if (typeof msg.content === 'string' && msg.content.trim()) {
    return msg.content.trim();
  }
  if (Array.isArray(msg.blocks)) {
    return msg.blocks
      .map((b) => (typeof b.text === 'string' ? b.text : ''))
      .filter(Boolean)
      .join('\n')
      .trim();
  }
  return '';
}

async function selectAutoModel(
  request: APIRequestContext,
  token: string,
  botId: string,
  conversationId: string,
  promptText: string,
): Promise<{
  selectionId?: string;
  resolvedModel?: string;
  decisionSource?: string;
}> {
  // Probe CR-037 JEV AUTO decisioning in dry-run mode first so we confirm JEV
  // eligibility and capture the AUTO-selected target model without double-billing
  // a dip before CloudExecutor invokes JEV live on the actual run.
  const jevResp = await request.post(`${BASE_URL}/api/v1/inference/jev/decide`, {
    headers: authHeaders(token),
    data: {
      selection_mode: 'auto',
      bot_id: botId,
      conversation_id: conversationId,
      prompt: promptText.slice(0, 2000),
      dry_run: true,
    },
  });
  if (jevResp.ok()) {
    const jevData = (await jevResp.json()) as {
      decision_id?: string;
      resolved_model?: string;
      selection_mode?: string;
      jev_invoked?: boolean;
    };
    if (jevData.resolved_model) {
      return {
        selectionId: jevData.decision_id,
        resolvedModel: jevData.resolved_model,
        decisionSource: jevData.jev_invoked ? 'jev_auto' : 'auto',
      };
    }
  }

  // Fallback probe via CR-010 POST /api/v1/bots/{botId}/runs/select using canonical ModelSelection.
  const resp = await request.post(
    `${BASE_URL}/api/v1/bots/${encodeURIComponent(botId)}/runs/select`,
    {
      headers: authHeaders(token),
      data: {
        conversation_id: conversationId,
        task_excerpt: promptText.slice(0, 500),
        selection: {
          mode: 'cloud',
          reasoning_effort: 'auto',
        },
        prompt_payload: {
          blocks: [{ kind: 'text', text: promptText }],
        },
        stage_prompt: false,
      },
    },
  );
  if (resp.ok()) {
    const data = (await resp.json()) as {
      selection_id?: string;
      resolved_target?: string;
      model_id?: string;
      target?: string;
      resolved_model?: string;
      decision_source?: string;
    };
    return {
      selectionId: data.selection_id,
      resolvedModel:
        data.resolved_target ||
        data.resolved_model ||
        data.model_id ||
        data.target ||
        'auto',
      decisionSource: data.decision_source || 'auto',
    };
  }
  return { resolvedModel: 'auto', decisionSource: 'auto' };
}

async function fetchRunFailedEventDetails(
  request: APIRequestContext,
  token: string,
  runId: string,
): Promise<{ errorCode?: string; errorMessage?: string }> {
  const evResp = await request
    .get(`${BASE_URL}/api/v1/runs/${encodeURIComponent(runId)}/events`, {
      headers: authHeaders(token, { Accept: 'text/event-stream' }),
      timeout: 15_000,
    })
    .catch(() => null);
  if (!evResp || !evResp.ok()) {
    return {};
  }
  const sseText = await evResp.text().catch(() => '');
  let currentEvent = '';
  let dataLines: string[] = [];
  const tryParseFrame = (): { errorCode?: string; errorMessage?: string } | null => {
    if (dataLines.length === 0) {
      return null;
    }
    const rawData = dataLines.join('\n').trim();
    dataLines = [];
    if (!rawData) {
      return null;
    }
    try {
      const parsed = JSON.parse(rawData) as {
        type?: string;
        status?: string;
        error_code?: string;
        error_message?: string;
        reason?: string;
        data?: {
          type?: string;
          error_code?: string;
          error_message?: string;
          reason?: string;
        };
      };
      const payload = parsed.data && typeof parsed.data === 'object' ? parsed.data : undefined;
      const errorCode = payload?.error_code || parsed.error_code || undefined;
      const errorMessage =
        payload?.error_message ||
        payload?.reason ||
        parsed.error_message ||
        parsed.reason ||
        undefined;
      if (
        currentEvent === 'run.failed' ||
        parsed.type === 'run.failed' ||
        payload?.type === 'run.failed' ||
        errorCode ||
        errorMessage
      ) {
        return {
          errorCode,
          errorMessage,
        };
      }
    } catch {
      // Ignore non-JSON SSE frames.
    }
    return null;
  };

  let found: { errorCode?: string; errorMessage?: string } = {};
  for (const rawLine of sseText.split(/\r?\n/)) {
    const line = rawLine.trimEnd();
    if (line === '') {
      const parsed = tryParseFrame();
      if (parsed && (parsed.errorCode || parsed.errorMessage)) {
        found = parsed;
      }
      currentEvent = '';
      continue;
    }
    if (line.startsWith('event:')) {
      currentEvent = line.slice('event:'.length).trim();
    } else if (line.startsWith('data:')) {
      dataLines.push(line.slice('data:'.length).trimStart());
    }
  }
  const trailing = tryParseFrame();
  if (trailing && (trailing.errorCode || trailing.errorMessage)) {
    found = trailing;
  }
  return found;
}

async function sendTaskAndWaitForReply(
  request: APIRequestContext,
  token: string,
  botId: string,
  conversationId: string,
  promptText: string,
  priorAssistantCount: number,
): Promise<{ runId: string; replyText: string; selectedModel: string }> {
  const sel = await selectAutoModel(request, token, botId, conversationId, promptText);
  let selectedModel = sel.resolvedModel || 'auto';

  const idempKey = `live-e2e-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
  let runId = '';

  // Omit inline `selection` so SendMessage leaves pin.ResolvedModel empty and
  // CloudExecutor.resolveWithJevIfConfigured resolves the bot's persisted
  // `default_selection: { mode: "cloud", reasoning_effort: "auto" }` through
  // live CR-037 JEV AUTO routing (billing mandatory `jev-decision-dip` + LLM tokens).
  const msgResp = await request.post(
    `${BASE_URL}/api/v1/conversations/${encodeURIComponent(conversationId)}/messages`,
    {
      headers: authHeaders(token, { 'Idempotency-Key': idempKey }),
      data: {
        blocks: [{ kind: 'text', text: promptText }],
      },
    },
  );
  if (msgResp.ok()) {
    runId = msgResp.headers()['x-hugo-run-id'] || '';
    const body = (await msgResp.json().catch(() => ({}))) as {
      run_id?: string;
      id?: string;
    };
    if (!runId && body.run_id) {
      runId = body.run_id;
    }
  } else {
    // Fallback to explicit conversation runs endpoint when messages returns non-2xx.
    const runResp = await request.post(
      `${BASE_URL}/api/v1/bots/${encodeURIComponent(botId)}/conversations/${encodeURIComponent(conversationId)}/runs`,
      {
        headers: authHeaders(token, { 'Idempotency-Key': `${idempKey}-run` }),
        data: {
          selection: { mode: 'cloud', reasoning_effort: 'auto' },
          prompt_payload: {
            blocks: [{ kind: 'text', text: promptText }],
          },
        },
      },
    );
    expect(
      runResp.ok(),
      `failed to start companion task run (HTTP ${msgResp.status()} / ${runResp.status()}): ${await runResp.text()}`,
    ).toBe(true);
    const runBody = (await runResp.json().catch(() => ({}))) as {
      run_id?: string;
      id?: string;
    };
    runId = runBody.run_id || runBody.id || '';
  }

  // Poll messages & run status until the new assistant reply lands and run finishes.
  const deadline = Date.now() + 120_000;
  let replyText = '';
  let lastRunStatus = '';

  while (Date.now() < deadline) {
    if (runId) {
      const rResp = await request.get(
        `${BASE_URL}/api/v1/runs/${encodeURIComponent(runId)}`,
        { headers: authHeaders(token) },
      );
      if (rResp.ok()) {
        const rData = (await rResp.json()) as {
          status?: string;
          resolved_model?: string;
          error_code?: string;
          error_message?: string;
          usage?: {
            error_code?: string;
            resolved_model?: string;
          };
        };
        lastRunStatus = rData.status || '';
        const reportedModel = (rData.resolved_model || rData.usage?.resolved_model || '').trim();
        if (reportedModel) {
          expect(
            reportedModel.toLowerCase(),
            `Run ${runId} resolved_model must report the completion model, not jev-decision-dip`,
          ).not.toContain('jev-decision-dip');
          selectedModel = reportedModel;
        }
        if (lastRunStatus === 'failed' || lastRunStatus === 'cancelled') {
          const failedEv = await fetchRunFailedEventDetails(request, token, runId);
          const errCode =
            failedEv.errorCode || rData.error_code || rData.usage?.error_code || '';
          const errMsg = failedEv.errorMessage || rData.error_message || '';
          throw new Error(
            `Run ${runId} ended in terminal failure status=${lastRunStatus} code=${errCode} msg=${errMsg}`,
          );
        }
      }
    }

    const listResp = await request.get(
      `${BASE_URL}/api/v1/conversations/${encodeURIComponent(conversationId)}/messages`,
      { headers: authHeaders(token) },
    );
    if (listResp.ok()) {
      const payload = (await listResp.json()) as
        | ConversationMessageItem[]
        | { items?: ConversationMessageItem[] };
      const items = Array.isArray(payload) ? payload : payload.items ?? [];
      const assistantMessages = items.filter((m) => getMessageRole(m) === 'assistant');
      if (assistantMessages.length > priorAssistantCount) {
        const latest = assistantMessages[assistantMessages.length - 1];
        const candidate = latest ? extractMessageText(latest) : '';
        if (candidate && (!runId || lastRunStatus === 'done' || lastRunStatus === '')) {
          replyText = candidate;
          break;
        }
      }
    }
    await new Promise((r) => setTimeout(r, 2_000));
  }

  expect(
    replyText.length,
    `Timed out waiting for assistant reply on conversation ${conversationId} (runId=${runId}, status=${lastRunStatus})`,
  ).toBeGreaterThan(0);

  return { runId: runId || 'unknown', replyText, selectedModel };
}

test.describe.serial('0- LIVE E2E: Individual Companion + HuGo Inference AUTO Mode', () => {
  test.skip(
    !LIVE_ENABLED,
    'Set HUGO_LIVE_COMPANION_E2E=1 (or run `make verify-live-companion`) to execute against a live HuGo stack.',
  );

  test.setTimeout(300_000);

  test.afterAll(() => {
    if (LIVE_ENABLED) {
      writeArtifactJSON('playwright-evidence.json', evidence);
    }
  });

  test('Stage 3: Individual UI sign-in, connected Companion verification & Prompt Identity check', async ({
    page,
    request,
  }) => {
    ensureArtifactsDir();
    const token = await resolveBearerToken(request);

    // Confirm individual (non-Org) tenancy via /api/v1/me.
    const meResp = await request.get(`${BASE_URL}/api/v1/me`, {
      headers: authHeaders(token),
    });
    expect(meResp.ok(), `/api/v1/me failed: HTTP ${meResp.status()}`).toBe(true);
    const me = (await meResp.json()) as {
      account_id?: string;
      account?: { id?: string; kind?: string };
      membership_type?: string;
      account_kind?: string;
    };
    evidence.account_id = me.account_id || me.account?.id || '';
    evidence.account_kind = (me.account_kind || me.account?.kind || '').toLowerCase();
    evidence.membership_type = (me.membership_type || '').toLowerCase();
    const hasIndividualSignal =
      evidence.membership_type === 'individual' ||
      evidence.account_kind === 'personal' ||
      evidence.account_kind === 'individual';
    const hasOrgSignal =
      evidence.membership_type === 'member' ||
      evidence.account_kind === 'team' ||
      evidence.account_kind === 'org' ||
      evidence.account_kind === 'organization';
    expect(
      hasIndividualSignal && !hasOrgSignal,
      `Expected explicit individual/personal account from /api/v1/me, got membership_type=${evidence.membership_type || '<missing>'} kind=${evidence.account_kind || '<missing>'}`,
    ).toBe(true);

    // Record starting balance before executing tasks.
    const startBalResp = await request.get(`${BASE_URL}/api/v1/billing/balance`, {
      headers: authHeaders(token),
    });
    if (startBalResp.ok()) {
      const bal = (await startBalResp.json()) as { balance_micros?: number };
      if (typeof bal.balance_micros === 'number') {
        evidence.billing.starting_balance_micros = bal.balance_micros;
      }
    }

    // Sign in through Playwright UI.
    await signInViaUI(page, token);

    // Verify top-right runtime status pill reflects >= 1 connected companion.
    const trigger = page.getByTestId('runtime-status-trigger');
    await expect(trigger).toBeVisible({ timeout: 25_000 });
    await expect
      .poll(
        async () =>
          Number((await trigger.getAttribute('data-connected-companions')) ?? '0'),
        {
          timeout: 30_000,
          message: 'Expected top-right runtime-status-trigger to show >= 1 connected companion',
        },
      )
      .toBeGreaterThanOrEqual(1);

    await trigger.click();
    const popover = page.getByTestId('runtime-status-popover');
    await expect(popover).toBeVisible({ timeout: 10_000 });
    const ss1 = path.join(ARTIFACTS_DIR, '01-workspace-companion-connected.png');
    await page.screenshot({ path: ss1, fullPage: true });
    evidence.screenshots.push(ss1);
    evidence.checks.ui_companion_connected = true;

    // Visit Companions screen and capture evidence screenshot.
    await page.goto(`${BASE_URL}/companions`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('screen-companions')).toBeVisible({ timeout: 20_000 });
    const ss2 = path.join(ARTIFACTS_DIR, '02-companions-view.png');
    await page.screenshot({ path: ss2, fullPage: true });
    evidence.screenshots.push(ss2);

    // Visit Devices screen (`screen-devices`) and verify paired companion appears linked/online with clean attribution.
    await page.goto(`${BASE_URL}/devices`, { waitUntil: 'domcontentloaded' });
    await expect(page.getByTestId('screen-devices')).toBeVisible({ timeout: 20_000 });
    await expect(page.getByTestId('devices-list')).toBeVisible({ timeout: 20_000 });
    const companionRow = COMPANION_DEVICE_ID
      ? page.locator(
          `[data-testid="device-row"][data-device-id="${COMPANION_DEVICE_ID}"]`,
        )
      : page
          .getByTestId('device-row')
          .filter({ hasText: COMPANION_NAME })
          .first();
    await expect(
      companionRow,
      `Expected paired companion "${COMPANION_NAME}" (${COMPANION_DEVICE_ID || 'by name'}) in /devices list`,
    ).toBeVisible({ timeout: 20_000 });
    await expect(companionRow).toContainText(COMPANION_NAME);
    await expect(companionRow).toContainText(/COMPANION/i);
    const statusPill = companionRow.getByTestId('device-status-pill');
    await expect(statusPill).toBeVisible({ timeout: 10_000 });
    await expect(statusPill).toHaveText(/Linked/i);
    assertNoTemplateLeaks(await companionRow.innerText(), '/devices companion row');
    const ss2b = path.join(ARTIFACTS_DIR, '02b-devices-view.png');
    await page.screenshot({ path: ss2b, fullPage: true });
    evidence.screenshots.push(ss2b);
    evidence.checks.ui_devices_verified = true;

    // Create or reuse companion-targeted bot configured for HuGo Inference + AUTO mode.
    const listBotsResp = await request.get(`${BASE_URL}/api/v1/bots`, {
      headers: authHeaders(token),
    });
    expect(listBotsResp.ok(), `GET /api/v1/bots failed: HTTP ${listBotsResp.status()}`).toBe(true);
    const botsPayload = (await listBotsResp.json()) as
      | Array<{ id: string; name: string }>
      | { items?: Array<{ id: string; name: string }> };
    const existingBots = Array.isArray(botsPayload)
      ? botsPayload
      : botsPayload.items ?? [];
    const existing = existingBots.find((b) => b.name === BOT_NAME);

    const instructions = [
      'You are {{bot_name}} operating on {{companion_name}} for {{owner_name}} ({{tenancy_mode}}) in {{routing_mode}} mode at {{current_time}}.',
      'Always answer concisely in structured markdown, state your exact bot display name when asked, and verify all arithmetic accurately.',
    ].join('\n');

    if (existing) {
      evidence.bot_id = existing.id;
      const patchResp = await request.patch(
        `${BASE_URL}/api/v1/bots/${encodeURIComponent(existing.id)}`,
        {
          headers: authHeaders(token),
          data: {
            instructions,
            placement: 'host_with_failover',
            approval_mode: 'auto',
            memory_on: true,
            default_selection: { mode: 'cloud', reasoning_effort: 'auto' },
          },
        },
      );
      expect(
        patchResp.ok(),
        `PATCH /api/v1/bots/${existing.id} failed: HTTP ${patchResp.status()}: ${await patchResp.text()}`,
      ).toBe(true);
    } else {
      const createResp = await request.post(`${BASE_URL}/api/v1/bots`, {
        headers: authHeaders(token, {
          'Idempotency-Key': `live-e2e-bot-${Date.now()}`,
        }),
        data: {
          name: BOT_NAME,
          instructions,
          placement: 'host_with_failover',
          approval_mode: 'auto',
          memory_on: true,
          default_selection: { mode: 'cloud', reasoning_effort: 'auto' },
        },
      });
      expect(
        createResp.ok(),
        `POST /api/v1/bots failed: HTTP ${createResp.status()}: ${await createResp.text()}`,
      ).toBe(true);
      const created = (await createResp.json()) as { id: string };
      evidence.bot_id = created.id;
    }
    expect(evidence.bot_id).toBeTruthy();

    // Verify Prompt Preview hydrates real bot display name & interpolates SOUL.md with zero leaks.
    const previewResp = await request.post(`${BASE_URL}/api/v1/prompt-preview`, {
      headers: authHeaders(token),
      data: {
        bot_id: evidence.bot_id,
        scenario: 'chat',
      },
    });
    expect(
      previewResp.ok(),
      `POST /api/v1/prompt-preview failed: HTTP ${previewResp.status()}: ${await previewResp.text()}`,
    ).toBe(true);
    const previewBody = (await previewResp.json()) as {
      pack_sha?: string;
      blocks?: Array<{ slot_id: string; text?: string }>;
    };
    writeArtifactJSON('prompt-preview.json', previewBody);

    const blocks = previewBody.blocks ?? [];
    const identityBlock =
      blocks.find((b) => b.slot_id === 'core.identity')?.text ?? '';
    const soulBlock = blocks.find((b) => b.slot_id === 'core.soul')?.text ?? '';
    const combinedPreview = blocks.map((b) => b.text ?? '').join('\n');

    expect(
      identityBlock,
      `core.identity must contain interpolated bot display name "${BOT_NAME}"`,
    ).toContain(BOT_NAME);
    expect(
      identityBlock,
      'core.identity must never display raw bot ULID as display name',
    ).not.toContain(`You are ${evidence.bot_id}`);
    expect(
      soulBlock,
      `core.soul must interpolate {{bot_name}} -> "${BOT_NAME}"`,
    ).toContain(BOT_NAME);
    assertNoTemplateLeaks(combinedPreview, 'POST /api/v1/prompt-preview', [
      evidence.bot_id,
      evidence.account_id,
    ]);

    // Capture Prompt Studio screenshot on the registered bot-scoped S46 route.
    await page.goto(
      `${BASE_URL}/bots/${encodeURIComponent(evidence.bot_id)}/prompts`,
      { waitUntil: 'domcontentloaded' },
    );
    await page.waitForTimeout(1_500);
    const ss3 = path.join(ARTIFACTS_DIR, '03-prompt-preview-identity.png');
    await page.screenshot({ path: ss3, fullPage: true });
    evidence.screenshots.push(ss3);
    evidence.checks.prompt_identity_interpolated = true;
  });

  test('Stage 4: Execute Task 1 (Workspace Brief + Identity) & Task 2 (Checklist + Deterministic Math)', async ({
    page,
    request,
  }) => {
    const token = await resolveBearerToken(request);
    expect(evidence.bot_id).toBeTruthy();

    // Create a fresh conversation for this live validation run.
    const convResp = await request.post(
      `${BASE_URL}/api/v1/bots/${encodeURIComponent(evidence.bot_id)}/conversations`,
      {
        headers: authHeaders(token, {
          'Idempotency-Key': `live-e2e-conv-${Date.now()}`,
        }),
        data: {
          title: `Live Companion E2E ${new Date().toISOString()}`,
        },
      },
    );
    expect(
      convResp.ok(),
      `create conversation failed: HTTP ${convResp.status()}: ${await convResp.text()}`,
    ).toBe(true);
    const conv = (await convResp.json()) as { id: string };
    evidence.conversation_id = conv.id;

    const fixture = readWorkspaceFixture();

    // Task 1: Companion Workspace Engineering Brief + Identity Verification.
    const task1Prompt = [
      'Task 1 — Companion Engineering Brief & Identity Check:',
      '1. State your exact bot display name from your system identity.',
      '2. Summarize the companion workspace service configuration and metrics below in structured markdown (include the service name, region, SLO availability target, and total requests):',
      '',
      '```yaml',
      fixture.serviceConfig.trim(),
      '```',
      '',
      '```json',
      fixture.metricsJson.trim(),
      '```',
    ].join('\n');

    const t1 = await sendTaskAndWaitForReply(
      request,
      token,
      evidence.bot_id,
      evidence.conversation_id,
      task1Prompt,
      0,
    );
    evidence.task_run_ids.push(t1.runId);
    evidence.auto_selected_models.push(t1.selectedModel);
    evidence.task1_excerpt = t1.replyText.slice(0, 600);

    expect(t1.replyText.length, 'Task 1 output too short').toBeGreaterThan(60);
    expect(
      t1.replyText,
      `Task 1 output must report interpolated bot display name "${BOT_NAME}"`,
    ).toContain(BOT_NAME);
    expect(t1.replyText).toContain('hugo-companion-service');
    expect(t1.replyText).toContain('us-central1');
    expect(t1.replyText).toMatch(/99\.95/);
    assertNoTemplateLeaks(t1.replyText, 'Task 1 assistant response', [
      evidence.bot_id,
      evidence.account_id,
      evidence.companion_device_id,
    ]);
    evidence.checks.task1_validated = true;

    // Task 2: Multi-turn Release-Readiness Checklist + Deterministic Math Validation.
    const task2Prompt = [
      'Task 2 — Release Readiness Checklist & Deterministic Metrics Verification:',
      'Using the same service context, provide:',
      '1. A concise 3-item markdown release-readiness checklist.',
      '2. Exact answers to these three deterministic checks (write the exact numbers clearly):',
      '   - Total end-to-end latency sum: 145 + 280 + 75 ms',
      '   - Observed success rate percentage when 3 of 1200 requests failed: (1197 / 1200) * 100',
      '   - Exact product: 17 * 24',
    ].join('\n');

    const t2 = await sendTaskAndWaitForReply(
      request,
      token,
      evidence.bot_id,
      evidence.conversation_id,
      task2Prompt,
      1,
    );
    evidence.task_run_ids.push(t2.runId);
    evidence.auto_selected_models.push(t2.selectedModel);
    evidence.task2_excerpt = t2.replyText.slice(0, 600);

    expect(t2.replyText.length, 'Task 2 output too short').toBeGreaterThan(60);
    expect(t2.replyText, 'Task 2 must compute 145 + 280 + 75 = 500').toContain('500');
    expect(t2.replyText, 'Task 2 must compute (1197/1200)*100 = 99.75').toContain('99.75');
    expect(t2.replyText, 'Task 2 must compute 17 * 24 = 408').toContain('408');
    expect(t2.replyText, 'Task 2 must include structured markdown checklist items').toMatch(
      /(^|\n)\s*([-*]|\d+\.)\s+/m,
    );
    assertNoTemplateLeaks(t2.replyText, 'Task 2 assistant response', [
      evidence.bot_id,
      evidence.account_id,
      evidence.companion_device_id,
    ]);
    evidence.checks.task2_validated = true;

    // Reload chat UI in Playwright on the registered conversation route to verify durable persisted history rendering.
    await signInViaUI(page, token);
    await page.goto(
      `${BASE_URL}/bots/${encodeURIComponent(evidence.bot_id)}/c/${encodeURIComponent(evidence.conversation_id)}`,
      { waitUntil: 'domcontentloaded' },
    );
    await page.waitForTimeout(2_000);
    await page.reload({ waitUntil: 'domcontentloaded' });
    await expect
      .poll(
        async () => (await page.locator('body').innerText()).includes('hugo-companion-service'),
        {
          timeout: 20_000,
          message: 'Expected reloaded chat UI to render persisted Task 1 conversation history',
        },
      )
      .toBe(true);
    const renderedChatText = await page.locator('body').innerText();
    assertNoTemplateLeaks(renderedChatText, 'Reloaded chat UI history');

    const ss4 = path.join(ARTIFACTS_DIR, '04-chat-history-verified.png');
    await page.screenshot({ path: ss4, fullPage: true });
    evidence.screenshots.push(ss4);
  });

  test('Stage 5: Verify Logged History API & Logged Billing / Metering API', async ({
    request,
  }) => {
    const token = await resolveBearerToken(request);
    expect(evidence.conversation_id).toBeTruthy();

    // 1. Verify persisted conversation & message history via API.
    const msgListResp = await request.get(
      `${BASE_URL}/api/v1/conversations/${encodeURIComponent(evidence.conversation_id)}/messages`,
      { headers: authHeaders(token) },
    );
    expect(
      msgListResp.ok(),
      `GET /api/v1/conversations/${evidence.conversation_id}/messages failed: HTTP ${msgListResp.status()}`,
    ).toBe(true);
    const msgPayload = (await msgListResp.json()) as
      | ConversationMessageItem[]
      | { items?: ConversationMessageItem[] };
    const messages = Array.isArray(msgPayload) ? msgPayload : msgPayload.items ?? [];
    writeArtifactJSON('history.json', {
      conversation_id: evidence.conversation_id,
      bot_id: evidence.bot_id,
      message_count: messages.length,
      messages,
    });

    const userCount = messages.filter((m) => getMessageRole(m) === 'user').length;
    const assistantMessages = messages.filter((m) => getMessageRole(m) === 'assistant');
    expect(userCount, 'Expected >= 2 persisted user messages').toBeGreaterThanOrEqual(2);
    expect(assistantMessages.length, 'Expected >= 2 persisted assistant messages').toBeGreaterThanOrEqual(2);
    const combinedAssistantHistory = assistantMessages.map(extractMessageText).join('\n');
    for (const [idx, am] of assistantMessages.entries()) {
      assertNoTemplateLeaks(
        extractMessageText(am),
        `Persisted assistant message #${idx + 1}`,
        [evidence.bot_id, evidence.account_id, evidence.companion_device_id],
      );
    }
    for (const needle of [BOT_NAME, 'hugo-companion-service', 'us-central1', '99.95', '500', '99.75', '408']) {
      expect(
        combinedAssistantHistory,
        `Persisted assistant history missing expected verified fact "${needle}"`,
      ).toContain(needle);
    }
    evidence.checks.history_persisted = true;

    // 2. Verify billing & usage metering records for the individual account.
    const usageResp = await request.get(
      `${BASE_URL}/api/v1/billing/usage?bot_id=${encodeURIComponent(evidence.bot_id)}&limit=50`,
      { headers: authHeaders(token) },
    );
    expect(
      usageResp.ok(),
      `GET /api/v1/billing/usage failed: HTTP ${usageResp.status()}`,
    ).toBe(true);
    const usagePayload = (await usageResp.json()) as
      | Array<Record<string, unknown>>
      | { items?: Array<Record<string, unknown>> };
    const usageItems = Array.isArray(usagePayload)
      ? usagePayload
      : usagePayload.items ?? [];

    const summaryResp = await request.get(
      `${BASE_URL}/api/v1/billing/usage/summary?group_by=hosted_by&bot_id=${encodeURIComponent(evidence.bot_id)}`,
      { headers: authHeaders(token) },
    );
    const summaryData = summaryResp.ok() ? await summaryResp.json() : null;

    const endBalResp = await request.get(`${BASE_URL}/api/v1/billing/balance`, {
      headers: authHeaders(token),
    });
    const endBalData = endBalResp.ok()
      ? ((await endBalResp.json()) as { balance_micros?: number })
      : null;
    if (endBalData && typeof endBalData.balance_micros === 'number') {
      evidence.billing.ending_balance_micros = endBalData.balance_micros;
    }

    const knownRunIds = new Set(
      evidence.task_run_ids.filter((id) => Boolean(id) && id !== 'unknown'),
    );
    const runScopedItems =
      knownRunIds.size > 0
        ? usageItems.filter((item) => knownRunIds.has(String(item.run_id ?? '')))
        : [];
    const inspectedItems = runScopedItems.length > 0 ? runScopedItems : usageItems;

    let totalTokens = 0;
    let billedMicros = 0;
    let jevDipCount = 0;
    const executedModels: string[] = [];
    for (const item of inspectedItems) {
      // gen.RunUsageItem nests token counts under `tokens` and exposes `sku`, `kind`, `call_kind`, `model`, `model_ref`, `billed_cost_micros`.
      const nestedTokens =
        item.tokens && typeof item.tokens === 'object'
          ? (item.tokens as Record<string, unknown>)
          : null;
      const toks = Number(nestedTokens?.total_tokens ?? item.total_tokens ?? 0);
      const inToks = Number(nestedTokens?.input_tokens ?? item.input_tokens ?? 0);
      const outToks = Number(nestedTokens?.output_tokens ?? item.output_tokens ?? 0);
      totalTokens += toks > 0 ? toks : inToks + outToks;
      billedMicros += Number(
        item.billed_cost_micros ?? item.billed_micros ?? item.cost_micros ?? 0,
      );
      const sku = String(item.sku ?? '').toLowerCase();
      const modelRef = String(item.model_ref ?? '').toLowerCase();
      const kind = String(item.kind ?? '').toLowerCase();
      const callKind = String(item.call_kind ?? '').toLowerCase();
      const model = String(item.model ?? '').toLowerCase();
      const isJevDip =
        sku === 'jev-decision-dip' ||
        sku.includes('jev') ||
        modelRef.includes('jev-decision-dip') ||
        kind === 'router' ||
        callKind === 'router' ||
        model.includes('jev-decision-dip');
      if (isJevDip) {
        jevDipCount += 1;
      } else {
        const execModel = String(item.model_ref ?? item.model ?? '').trim();
        if (execModel) {
          executedModels.push(execModel);
        }
      }
    }

    if (executedModels.length > 0) {
      evidence.auto_selected_models = executedModels;
    }

    const jevDipFound = jevDipCount > 0;
    evidence.billing.usage_event_count = inspectedItems.length;
    evidence.billing.total_tokens = totalTokens;
    evidence.billing.billed_micros = billedMicros;
    evidence.billing.jev_decision_dip_found = jevDipFound;
    evidence.billing.jev_dip_count = jevDipCount;

    writeArtifactJSON('billing.json', {
      run_ids: Array.from(knownRunIds),
      inspected_item_count: inspectedItems.length,
      usage_items: usageItems,
      usage_summary: summaryData,
      balance: endBalData,
      totals: evidence.billing,
    });

    expect(
      inspectedItems.length,
      'Expected >= 2 billing/usage ledger entries (mandatory jev-decision-dip + LLM completion tokens)',
    ).toBeGreaterThanOrEqual(2);
    expect(
      jevDipFound,
      'Expected mandatory jev-decision-dip billing entry recorded for AUTO-routed runs',
    ).toBe(true);
    expect(
      jevDipCount,
      `Expected >= ${Math.max(1, knownRunIds.size)} mandatory jev-decision-dip entries (1 per AUTO task run)`,
    ).toBeGreaterThanOrEqual(Math.max(1, knownRunIds.size));
    expect(
      totalTokens,
      'Expected positive token usage recorded in billing ledger',
    ).toBeGreaterThan(0);
    expect(
      billedMicros,
      'Expected positive billed_cost_micros recorded in billing ledger',
    ).toBeGreaterThan(0);
    evidence.checks.billing_metered = true;
  });
});
