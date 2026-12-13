import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { HugoEvent } from '@hugo/api-client-ts';
import { WebAppShell } from '../../app/router';
import type { PermissionCheck } from '../../app/auth';
import { ChatRoute } from './index';

const STUB_BUILD_INFO = {
  version: '0.1.0.200.abc123456',
  baseVersion: '0.1.0',
  build: '200',
  commit: 'abc1234567890abcdef1234567890abcdef12345',
  shortHash: 'abc123456',
  buildDate: '2026-10-27T14:00:00Z',
};

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'conversation', act: 'read' },
  { obj: 'conversation', act: 'write' },
  { obj: 'run', act: 'read' },
  { obj: 'run', act: 'write' },
  { obj: 'approval', act: 'read' },
  { obj: 'approval', act: 'answer' },
  { obj: 'model_profile', act: 'write' },
  { obj: 'research', act: 'write' },
  { obj: 'self', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'conversation', act: 'read' },
  { obj: 'approval', act: 'read' },
  { obj: 'self', act: 'read' },
];

const SEEDED_MODELS = [
  {
    id: 'grok-4',
    provider: 'xai',
    display_name: 'Grok 4',
    context_window: 256000,
    vision: true,
    tool_calls: true,
    reasoning_effort: true,
    input_per_mtok_micros: 3000000,
    output_per_mtok_micros: 15000000,
  },
  {
    id: 'claude-sonnet-4-5',
    provider: 'anthropic',
    display_name: 'Claude Sonnet 4.5',
    context_window: 200000,
    vision: true,
    tool_calls: true,
    reasoning_effort: true,
    input_per_mtok_micros: 3000000,
    output_per_mtok_micros: 15000000,
  },
];

const RUN_USAGE_RECEIPT = {
  run_id: 'run_live_1',
  cloud_billed: {
    events: 1,
    tokens: { input_tokens: 120, output_tokens: 80, total_tokens: 200 },
    billed_cost_micros: 1500,
    estimated_provider_cost_micros: 1200,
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
  total_tokens: { input_tokens: 120, output_tokens: 80, total_tokens: 200 },
  total_billed_micros: 1500,
  total_estimated_provider_micros: 1200,
  items: [],
};

function jsonResponse(body: unknown, status = 200, headers?: Record<string, string>) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...(headers ?? {}) },
  });
}

function makeQueryClient() {
  return new QueryClient({ defaultOptions: { queries: { retry: false } } });
}

afterEach(() => {
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
  cleanup();
  vi.restoreAllMocks();
});

describe('WEB-CHAT (S03 Chat + CR-009 Research + CR-010 Model Selector)', () => {
  it('AC1: Sends a message, streams run.delta tokens, expands activity-row, stops run via run-cancel, attaches files, and opens run-usage-receipt', async () => {
    const user = userEvent.setup();
    const sentPayloads: Array<{ body: unknown; idempotencyKey: string | null }> = [];
    const cancelledRuns: string[] = [];
    const uploadedFiles: string[] = [];
    let emitRunEvent!: (ev: HugoEvent) => void;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          models: { main: { engine: 'fake', model: 'fake-smart' } },
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        if (input.method === 'POST') {
          return jsonResponse({ id: 'conv_new_2', title: 'New chat' }, 201);
        }
        return jsonResponse({
          items: [{ id: 'conv_1', title: 'Weekly CRM lead export' }],
        });
      }
      if (url.pathname === '/api/v1/conversations/conv_1/messages') {
        if (input.method === 'POST') {
          sentPayloads.push({
            body: await input.json(),
            idempotencyKey: input.headers.get('Idempotency-Key'),
          });
          return jsonResponse(
            { run_id: 'run_live_1', resolved_model: 'cloud:xai/grok-4' },
            200,
            { 'X-Hugo-Run-Id': 'run_live_1' },
          );
        }
        return jsonResponse({
          items: [
            {
              id: 'msg_hist_1',
              kind: 'assistant',
              title: 'Welcome back to Atlas.',
              run_id: 'run_live_1',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/conversations/conv_new_2/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/blobs/uploads') {
        const body = (await input.json()) as { filename: string };
        uploadedFiles.push(body.filename);
        return jsonResponse({ ref: `blob:${body.filename}` }, 201);
      }
      if (url.pathname === '/api/v1/runs/run_live_1/cancel') {
        cancelledRuns.push('run_live_1');
        return jsonResponse({ status: 'cancelled' });
      }
      if (url.pathname === '/api/v1/runs/run_live_1/usage') {
        return jsonResponse(RUN_USAGE_RECEIPT);
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: ['/bots/bot_atlas/c/conv_1'],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
        screens={{
          S03: () => (
            <ChatRoute
              botId="bot_atlas"
              conversationId="conv_1"
              subscribeRunEvents={(_runId, onEvent) => {
                emitRunEvent = onEvent;
                return () => {};
              }}
            />
          ),
        }}
      />,
    );

    expect(await screen.findByText('Welcome back to Atlas.')).toBeInTheDocument();

    // Attach file via attach-file-input
    const file = new File(['hello'], 'leads.csv', { type: 'text/csv' });
    await user.upload(screen.getByTestId('attach-file-input'), file);
    await waitFor(() => {
      expect(uploadedFiles).toContain('leads.csv');
    });

    // Type and send message
    await user.type(screen.getByTestId('composer-input'), 'Summarize CRM leads');
    await user.click(screen.getByTestId('composer-send'));

    await waitFor(() => {
      expect(sentPayloads).toHaveLength(1);
    });
    expect(sentPayloads[0]?.idempotencyKey).toMatch(/^msg-send-/);
    expect(screen.getByTestId('run-cancel')).toBeInTheDocument();

    // Emit streaming deltas + tool activity row
    act(() => {
      emitRunEvent({
        account_id: 'acct_acme',
        device_id: 'dev_1',
        seq: 1,
        fence: 1,
        at: '2026-12-12T00:00:01Z',
        bot_id: 'bot_atlas',
        conversation_id: 'conv_1',
        run_id: 'run_live_1',
        type: 'tool.started',
        data: {
          call_id: 'tc_1',
          tool: 'browser_navigate',
          kind: 'read',
          decision: 'allow',
          summary: 'Navigating to Acme CRM',
        },
      });
      emitRunEvent({
        account_id: 'acct_acme',
        device_id: 'dev_1',
        seq: 2,
        fence: 1,
        at: '2026-12-12T00:00:02Z',
        bot_id: 'bot_atlas',
        conversation_id: 'conv_1',
        run_id: 'run_live_1',
        type: 'tool.finished',
        data: {
          call_id: 'tc_1',
          tool: 'browser_navigate',
          kind: 'read',
          decision: 'allow',
          outcome: 'ok',
          summary: 'Exported leads from Acme CRM',
          duration_ms: 140,
        },
      });
      emitRunEvent({
        account_id: 'acct_acme',
        device_id: 'dev_1',
        seq: 3,
        fence: 1,
        at: '2026-12-12T00:00:03Z',
        bot_id: 'bot_atlas',
        conversation_id: 'conv_1',
        run_id: 'run_live_1',
        type: 'run.delta',
        data: {
          run_id: 'run_live_1',
          status: 'running',
          kind: 'text',
          text: 'Exported 25 leads.',
        },
      });
    });

    expect(await screen.findByText('Exported 25 leads.')).toBeInTheDocument();
    expect(screen.getByTestId('resolved-model-badge')).toHaveTextContent('cloud:xai/grok-4');

    // Expand tool activity row
    const activityToggle = screen.getByTestId('activity-row');
    await user.click(activityToggle);
    expect(screen.getByTestId('activity-row-detail')).toBeInTheDocument();

    // Cancel active run via run-cancel
    await user.click(screen.getByTestId('run-cancel'));
    await waitFor(() => {
      expect(cancelledRuns).toEqual(['run_live_1']);
    });

    // Expand per-run usage receipt (`run-usage-receipt`)
    await user.click(screen.getByTestId('run-usage-receipt'));
    expect(await screen.findByTestId('run-usage-receipt-drawer')).toBeInTheDocument();
    expect(screen.getByTestId('usage-bucket-cloud')).toHaveTextContent('$0.0015');
    expect(screen.getByTestId('usage-bucket-byok')).toHaveTextContent('$0.00 cloud charge');
    expect(screen.getByTestId('usage-totals')).toHaveTextContent('200 tokens');

    // Click conv-new to create and navigate to new conversation
    await user.click(screen.getByTestId('conv-new'));
    await waitFor(() => {
      expect(history.location.pathname).toBe('/bots/bot_atlas/c/conv_new_2');
    });
  });

  it('AC2: Handles 202 queued delivery when bot is offline and retries transparently once on 410 stage_expired', async () => {
    const user = userEvent.setup();
    let postAttempts = 0;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({ id: 'bot_atlas', name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_1', title: 'Offline queue test' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_1/messages') {
        if (input.method === 'POST') {
          postAttempts += 1;
          if (postAttempts === 1) {
            return jsonResponse({ code: 'stage_expired', status: 410 }, 410);
          }
          return jsonResponse({ message_id: 'msg_q_1' }, 202);
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: ['/bots/bot_atlas/c/conv_1'],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
        screens={{
          S03: () => (
            <ChatRoute
              botId="bot_atlas"
              conversationId="conv_1"
              initialSelectionId="stale_sel_1"
            />
          ),
        }}
      />,
    );

    expect(await screen.findByTestId('message-list-empty')).toBeInTheDocument();
    await user.type(screen.getByTestId('composer-input'), 'Queue this while offline');
    await user.click(screen.getByTestId('composer-send'));

    expect(await screen.findByTestId('chat-queued-banner')).toBeInTheDocument();
    expect(postAttempts).toBe(2);
  });

  it('AC-CR010-1: Exercises inline model selector (CLOUD, PROFILE, MANUAL, effort, save inline, manage profiles) and Auto Lockdown read-only badge', async () => {
    const user = userEvent.setup();
    const sentSelections: unknown[] = [];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({ id: 'bot_atlas', name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_1', title: 'Model selector test' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_1/messages') {
        if (input.method === 'POST') {
          const body = (await input.json()) as { selection?: unknown; mode?: string };
          sentSelections.push(body);
          return jsonResponse({ run_id: 'run_m_1' }, 200);
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: ['/bots/bot_atlas/c/conv_1'],
    });

    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
        screens={{
          S03: () => (
            <ChatRoute
              botId="bot_atlas"
              conversationId="conv_1"
              subscribeRunEvents={() => () => {}}
            />
          ),
        }}
      />,
    );

    // Open inline model selector pill
    const pill = await screen.findByTestId('model-selector-pill');
    expect(pill).toHaveTextContent('CLOUD');
    await user.click(pill);
    expect(screen.getByTestId('model-selector-popover')).toBeInTheDocument();

    // Switch to PROFILE, enter custom profile text, and save inline
    await user.click(screen.getByTestId('model-mode-profile'));
    await user.type(
      screen.getByTestId('model-profile-custom-input'),
      'Prioritize concise security reviews',
    );
    await user.click(screen.getByTestId('model-profile-save-inline'));
    await waitFor(() => {
      expect(screen.getAllByTestId('model-profile-pick').length).toBeGreaterThanOrEqual(3);
    });

    // Switch to MANUAL and pick cloud:xai/grok-4 + medium effort
    await user.click(screen.getByTestId('model-mode-manual'));
    const grokOption = (await screen.findAllByTestId('model-manual-pick')).find(
      (el) => el.getAttribute('data-model-ref') === 'cloud:xai/grok-4',
    );
    expect(grokOption).toBeDefined();
    expect(grokOption).toHaveTextContent('xAI');
    await user.click(grokOption!);
    await user.selectOptions(screen.getByTestId('model-effort-pick'), 'medium');
    expect(pill).toHaveTextContent('MANUAL · cloud:xai/grok-4 (medium)');

    // Enable CR-009 Research Mode toggle and send prompt
    await user.click(screen.getByTestId('composer-mode-research'));
    expect(screen.getByTestId('composer-mode-research')).toHaveAttribute('aria-pressed', 'true');
    await user.type(screen.getByTestId('composer-input'), 'Analyze competitor releases');
    await user.click(screen.getByTestId('composer-send'));

    expect(await screen.findByTestId('research-progress-card')).toBeInTheDocument();
    expect(sentSelections[0]).toMatchObject({
      mode: 'research',
      selection: {
        mode: 'manual',
        model_ref: 'cloud:xai/grok-4',
        reasoning_effort: 'medium',
      },
    });
    unmount();

    // Auto Lockdown (`cloud_auto_only`) disables pill and shows `CLOUD (Managed)`
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/c/conv_1'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
        screens={{
          S03: () => (
            <ChatRoute
              botId="bot_atlas"
              conversationId="conv_1"
              modelPolicy={{ lockMode: 'cloud_auto_only' }}
            />
          ),
        }}
      />,
    );

    const lockedPill = await screen.findByTestId('model-selector-pill');
    expect(lockedPill).toBeDisabled();
    expect(lockedPill).toHaveTextContent('CLOUD (Managed)');
  });

  it('AC3: Renders error state with retry recovery on API failure and offline state when network drops', async () => {
    const user = userEvent.setup();
    let failMessages = true;

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({ id: 'bot_atlas', name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_1', title: 'Main' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_1/messages') {
        return failMessages
          ? jsonResponse({ status: 403 }, 403)
          : jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/c/conv_1'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    const retryBtn = await screen.findByTestId('chat-error-retry');
    failMessages = false;
    await user.click(retryBtn);
    expect(await screen.findByTestId('composer-input')).toBeEnabled();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC4: Given viewer@acme.test, disables composer and hides conv-new when chat:write is absent in getMyPermissions', async () => {
    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_viewer', email: 'viewer@acme.test', name: 'Viewer' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: VIEWER_PERMS });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({ id: 'bot_atlas', name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_1', title: 'Read only' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_1/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/c/conv_1'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByText('Read-only conversation')).toBeInTheDocument();
    expect(screen.getByTestId('composer-input')).toBeDisabled();
    expect(screen.queryByTestId('conv-new')).not.toBeInTheDocument();
  });

  it('AC6: Mounts chat route cleanly inside WebAppShell with ui-version footer and bot-panel navigation', async () => {
    const user = userEvent.setup();
    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({ id: 'bot_atlas', name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_1', title: 'Main' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_1/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/bots/bot_atlas/c/conv_1'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-chat')).toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    await user.click(screen.getByTestId('bot-panel-open'));
    expect(await screen.findByTestId('screen-bot-panel')).toBeInTheDocument();
  });
});
