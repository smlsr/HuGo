import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { HugoEvent } from '@hugo/api-client-ts';
import { WebAppShell } from '../../app/router';
import type { PermissionCheck } from '../../app/auth';
import {
  ChatRoute,
  consumeRunEventStream,
  formatCanonicalModelRef,
  sendConversationMessage,
} from './index';
import type { ApiClient } from '../../app/api';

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
  { obj: 'model_profile', act: 'read' },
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
        const body = (await input.json()) as {
          sha256: string;
          size: number;
          content_type: string;
          finalize?: boolean;
          bot_id?: string;
        };
        if (body.finalize) {
          uploadedFiles.push(`finalized:${body.sha256}`);
          return jsonResponse(
            {
              sha256: body.sha256,
              size: body.size,
              content_type: body.content_type,
              exists: true,
            },
            200,
          );
        }
        uploadedFiles.push(`initiated:${body.sha256}`);
        return jsonResponse(
          {
            sha256: body.sha256,
            size: body.size,
            content_type: body.content_type,
            exists: false,
            upload_url: 'https://storage.localtest.me/blobs/upload-1',
            upload_method: 'PUT',
          },
          200,
        );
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

    // Attach file via attach-file-input (3-step initiate -> plain PUT upload_url -> finalize with fresh Idempotency-Key)
    const putCalls: Array<{
      url: string;
      method?: string;
      credentials?: RequestCredentials;
    }> = [];
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockImplementation(async (input, init) => {
        const target = typeof input === 'string' ? input : input.toString();
        putCalls.push({
          url: target,
          method: init?.method,
          credentials: init?.credentials,
        });
        return new Response(null, { status: 200 });
      });

    const file = new File(['hello'], 'leads.csv', { type: 'text/csv' });
    await user.upload(screen.getByTestId('attach-file-input'), file);
    await waitFor(() => {
      expect(uploadedFiles).toHaveLength(2);
    });
    expect(uploadedFiles[0]).toMatch(/^initiated:[0-9a-f]{64}$/);
    expect(uploadedFiles[1]).toMatch(/^finalized:[0-9a-f]{64}$/);
    expect(putCalls).toEqual([
      {
        url: 'https://storage.localtest.me/blobs/upload-1',
        method: 'PUT',
        credentials: 'omit',
      },
    ]);
    fetchSpy.mockRestore();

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

  it('AC2: Handles 202 queued delivery when bot is offline, never sends selection_id on typed sends, and retries explicit staged-only 410 stage_expired once', async () => {
    const user = userEvent.setup();
    const sentBodies: Array<Record<string, unknown>> = [];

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
          const body = (await input.json()) as Record<string, unknown>;
          sentBodies.push(body);
          return jsonResponse(
            { message_id: `msg_q_${sentBodies.length}` },
            202,
            { 'X-Hugo-Selection-Id': 'sel_receipt_1' },
          );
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
            <ChatRoute botId="bot_atlas" conversationId="conv_1" />
          ),
        }}
      />,
    );

    expect(await screen.findByTestId('message-list-empty')).toBeInTheDocument();
    await user.type(screen.getByTestId('composer-input'), 'Queue this while offline');
    await user.click(screen.getByTestId('composer-send'));

    expect(await screen.findByTestId('chat-queued-banner')).toBeInTheDocument();

    // Send a second typed turn even after X-Hugo-Selection-Id was returned on the first turn
    await user.type(screen.getByTestId('composer-input'), 'Second typed message');
    await user.click(screen.getByTestId('composer-send'));

    await waitFor(() => expect(sentBodies).toHaveLength(2));
    // Typed user turns ALWAYS send `{ blocks, selection }` and NEVER `selection_id`
    expect(sentBodies[0]?.selection_id).toBeUndefined();
    expect(sentBodies[0]?.selection).toEqual({ mode: 'cloud' });
    expect(sentBodies[1]?.selection_id).toBeUndefined();
    expect(sentBodies[1]?.selection).toEqual({ mode: 'cloud' });

    // Explicit staged-only send (no typed blocks): on HTTP 410, surface stage_expired cleanly and NEVER resend `{ blocks: [] }` (422)
    const stagedOnlyBodies: Array<Record<string, unknown>> = [];
    const stagedOnlyApi = {
      POST: vi.fn(async (_path: string, opts: { body: Record<string, unknown> }) => {
        stagedOnlyBodies.push(opts.body);
        return { response: new Response(null, { status: 410 }), data: undefined };
      }),
    } as unknown as ApiClient;
    await expect(
      sendConversationMessage(stagedOnlyApi, {
        conversationId: 'conv_1',
        text: '',
        stagedSelectionId: 'sel_staged_1',
        selection: { mode: 'cloud' },
      }),
    ).rejects.toThrow(/410/);
    expect(stagedOnlyBodies).toEqual([{ selection_id: 'sel_staged_1' }]);

    // Explicit staged send with non-empty fallback blocks retries once with `{ blocks, selection }` on HTTP 410
    const stagedFallbackBodies: Array<Record<string, unknown>> = [];
    const stagedFallbackApi = {
      POST: vi.fn(async (_path: string, opts: { body: Record<string, unknown> }) => {
        stagedFallbackBodies.push(opts.body);
        if (stagedFallbackBodies.length === 1) {
          return { response: new Response(null, { status: 410 }), data: undefined };
        }
        return { response: new Response(null, { status: 202 }), data: { message_id: 'm2' } };
      }),
    } as unknown as ApiClient;
    const outcome = await sendConversationMessage(stagedFallbackApi, {
      conversationId: 'conv_1',
      text: 'Fallback retry text',
      stagedSelectionId: 'sel_staged_2',
      selection: { mode: 'cloud' },
    });
    expect(outcome.retriedAfterStageExpired).toBe(true);
    expect(stagedFallbackBodies[0]).toEqual({ selection_id: 'sel_staged_2' });
    expect(stagedFallbackBodies[1]).toEqual({
      blocks: [{ kind: 'text', text: 'Fallback retry text' }],
      selection: { mode: 'cloud' },
    });
  });

  it('AC-CR010-1: Exercises inline model selector (CLOUD, PROFILE, MANUAL, effort, save inline, manage profiles) and Auto Lockdown read-only badge', async () => {
    const user = userEvent.setup();
    const sentSelections: unknown[] = [];
    const createdProfiles: Array<{ body: Record<string, unknown>; idempotencyKey: string | null }> = [];
    const serverProfiles = [
      {
        id: '01J0PROF000000000000000001',
        name: 'Adaptive NEON',
        description: 'Fast routing for routine questions',
        instructions: 'Route routine questions to fast models',
        scope: 'account',
      },
      {
        id: '01J0PROF000000000000000002',
        name: 'Deep Reasoning',
        description: 'Multi-step analysis with high effort',
        instructions: 'Use deep reasoning models for architecture tasks',
        scope: 'account',
      },
    ];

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
      if (url.pathname === '/api/v1/model-profiles' && input.method === 'GET') {
        return jsonResponse({ items: serverProfiles });
      }
      if (url.pathname === '/api/v1/model-profiles' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        createdProfiles.push({
          body,
          idempotencyKey: input.headers.get('Idempotency-Key'),
        });
        const created = {
          id: '01J0PROF000000000000000003',
          name: String(body.name ?? 'Saved profile'),
          description: String(body.description ?? ''),
          instructions: String(body.instructions ?? ''),
          scope: String(body.scope ?? 'user'),
        };
        serverProfiles.push(created);
        return jsonResponse(created, 201);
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

    // Switch to PROFILE, verify server profiles loaded, enter custom profile text, and save via POST /api/v1/model-profiles
    await user.click(screen.getByTestId('model-mode-profile'));
    await waitFor(() => {
      expect(screen.getAllByTestId('model-profile-pick')).toHaveLength(2);
    });
    await user.type(
      screen.getByTestId('model-profile-custom-input'),
      'Prioritize concise security reviews',
    );
    await user.click(screen.getByTestId('model-profile-save-inline'));
    await waitFor(() => {
      expect(screen.getAllByTestId('model-profile-pick')).toHaveLength(3);
    });
    expect(createdProfiles).toHaveLength(1);
    expect(createdProfiles[0]?.idempotencyKey).toMatch(/^model-profile-/);
    expect(createdProfiles[0]?.body).toMatchObject({
      scope: 'user',
      instructions: 'Prioritize concise security reviews',
    });
    expect(
      screen
        .getAllByTestId('model-profile-pick')
        .some((el) => el.getAttribute('data-profile-id') === '01J0PROF000000000000000003'),
    ).toBe(true);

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

  it('AC-R1a: Routes request_secret to Vault credentials, checks plugin:admin, sends skill_md, parses CRLF/event-header SSE, and avoids double-prefixed model refs', async () => {
    const user = userEvent.setup();
    const credentialBodies: Array<Record<string, unknown>> = [];
    const messageBodies: Array<Record<string, unknown>> = [];
    const skillBodies: Array<Record<string, unknown>> = [];
    let emitRunEvent!: (ev: HugoEvent) => void;

    const permsWithVaultAndPluginAdmin: readonly PermissionCheck[] = [
      ...OWNER_PERMS,
      { obj: 'credential', act: 'write' },
      { obj: 'plugin', act: 'admin' },
      { obj: 'skill', act: 'write' },
    ];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: permsWithVaultAndPluginAdmin });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({ id: 'bot_atlas', name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_1', title: 'Secret & skill test' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_1/messages') {
        if (input.method === 'POST') {
          const body = (await input.json()) as Record<string, unknown>;
          messageBodies.push(body);
          return jsonResponse({ run_id: 'run_sec_1' }, 200, { 'X-Hugo-Run-Id': 'run_sec_1' });
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/credentials' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        credentialBodies.push(body);
        return jsonResponse({ id: 'cred_vault_1' }, 201);
      }
      if (url.pathname === '/api/v1/skills/draft_sk_1/files/content') {
        return jsonResponse({
          skill_id: 'draft_sk_1',
          revision: 1,
          path: 'SKILL.md',
          content_type: 'text/markdown',
          encoding: 'utf8',
          content: '---\nname: weekly-crm-digest\ndescription: Summarizes weekly CRM pipeline metrics\n---\n\nRun CRM digest.\n',
        });
      }
      if (url.pathname === '/api/v1/skills' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        skillBodies.push(body);
        return jsonResponse({ id: 'sk_1' }, 201);
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({
          items: [
            {
              id: 'xai/grok-4',
              provider: 'xai',
              display_name: 'Grok 4 Prefixed',
              vision: true,
              tool_calls: true,
              reasoning_effort: true,
              context_window: 131072,
              pricing: { input_micros_per_1m: 3000, output_micros_per_1m: 15000 },
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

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
              subscribeRunEvents={(_runId, onEvent) => {
                emitRunEvent = onEvent;
                return () => {};
              }}
            />
          ),
        }}
      />,
    );

    await user.type(await screen.findByTestId('composer-input'), 'Start secret flow');
    await user.click(screen.getByTestId('composer-send'));
    await waitFor(() => expect(messageBodies).toHaveLength(1));

    act(() => {
      emitRunEvent({
        account_id: 'acct_acme',
        device_id: 'dev_1',
        seq: 1,
        fence: 1,
        at: '2026-12-12T00:00:01Z',
        bot_id: 'bot_atlas',
        conversation_id: 'conv_1',
        run_id: 'run_sec_1',
        type: 'question.asked',
        data: {
          id: 'q_sec_1',
          kind: 'request_secret',
          prompt: 'Provide Acme API key',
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
        run_id: 'run_sec_1',
        type: 'skill.proposed',
        data: {
          id: 'draft_sk_1',
          revision: 1,
          name: 'weekly-crm-digest',
          summary: 'Summarizes weekly CRM pipeline metrics',
          digest: 'sha256:abc',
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
        run_id: 'run_sec_1',
        type: 'plugin.installed',
        data: {
          name: 'crm-connector',
          version: '1.2.0',
          digest: 'sha256:def',
          signature_ok: true,
        },
      });
    });

    // #1: Secret goes ONLY to Vault /api/v1/credentials, NEVER /messages or DOM
    const secretPlaintext = 'sk-super-secret-value-999';
    const secretInput = await screen.findByTestId('question-input');
    await user.type(secretInput, secretPlaintext);
    await user.click(screen.getByTestId('question-submit'));

    await waitFor(() => {
      expect(credentialBodies).toHaveLength(1);
      expect(messageBodies).toHaveLength(2);
    });
    expect(credentialBodies[0]).toMatchObject({
      name: 'question:q_sec_1',
      scope: 'user',
      kind: 'api_token',
      payload: { token: secretPlaintext },
    });
    expect(JSON.stringify(messageBodies[1])).not.toContain(secretPlaintext);
    expect(messageBodies[1]).toEqual({
      blocks: [{ kind: 'text', text: 'Saved as credential question:q_sec_1' }],
    });
    expect(screen.queryByTestId('question-card')).not.toBeInTheDocument();
    expect(document.body.textContent ?? '').not.toContain(secretPlaintext);

    // #10: plugin:admin enables InstallCard button
    expect(screen.getByTestId('install-consent')).toBeEnabled();

    // #11: DraftSkillCard fetches drafted SKILL.md via getSkillFile and posts createSkill with expected_digest
    await user.click(screen.getByTestId('draft-save'));
    await waitFor(() => expect(skillBodies).toHaveLength(1));
    expect(skillBodies[0]).toMatchObject({
      bot_id: 'bot_atlas',
      source: 'authored',
      expected_digest: 'sha256:abc',
    });
    expect(String(skillBodies[0]?.skill_md)).toContain('Run CRM digest.');

    // #9: formatCanonicalModelRef does not double-prefix provider/id
    expect(formatCanonicalModelRef({ id: 'xai/grok-4', provider: 'xai' })).toBe(
      'cloud:xai/grok-4',
    );
    expect(formatCanonicalModelRef({ id: 'cloud:xai/grok-4', provider: 'xai' })).toBe(
      'cloud:xai/grok-4',
    );
    expect(formatCanonicalModelRef({ id: 'grok-4', provider: 'xai' })).toBe(
      'cloud:xai/grok-4',
    );

    // #2: consumeRunEventStream parses CRLF, event: header fallback, and EOF flush
    const encoder = new TextEncoder();
    const sseBody = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(
          encoder.encode(
            'event: run.metadata\r\ndata: {"run_id":"run_1","status":"finished"}\r\n\r\n' +
              'id: 2\r\nevent: run.delta\r\ndata: {"text":"final-chunk"}',
          ),
        );
        controller.close();
      },
    });
    const fakeApi = {
      GET: vi.fn(async () => ({
        response: new Response(sseBody, { status: 200 }),
      })),
    } as unknown as ApiClient;
    const received: HugoEvent[] = [];
    await consumeRunEventStream(
      fakeApi,
      'run_1',
      (ev) => received.push(ev),
      new AbortController().signal,
    );
    expect(received.map((e) => e.type)).toEqual(['run.metadata', 'run.delta']);
  });

  it('AC-R2a: Preserves SSE replay past initial run.metadata and finalizes on EOF, uploads partial-batch/in-flight files without leaks, and removes failed optimistic bubbles', async () => {
    const user = userEvent.setup();
    const sentPayloads: Array<{ blocks?: Array<Record<string, unknown>> }> = [];
    const blobInitCalls: string[] = [];
    const secondUploadGate: { release: (() => void) | null } = { release: null };
    let failNextMessageSend = false;

    const encoder = new TextEncoder();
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
        return jsonResponse({ items: [{ id: 'conv_r2', title: 'R2 Regression Chat' }] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/blobs/uploads' && input.method === 'POST') {
        const body = (await input.json()) as { sha256: string; content_type: string };
        blobInitCalls.push(body.sha256);
        if (blobInitCalls.length === 2) {
          await new Promise<void>((resolve) => {
            secondUploadGate.release = resolve;
          });
        }
        return jsonResponse({
          sha256: body.sha256,
          content_type: body.content_type,
          exists: true,
        });
      }
      if (url.pathname === '/api/v1/conversations/conv_r2/messages') {
        if (input.method === 'POST') {
          if (failNextMessageSend) {
            return jsonResponse({ status: 500, detail: 'upstream error' }, 500);
          }
          const body = (await input.json()) as { blocks?: Array<Record<string, unknown>> };
          sentPayloads.push(body);
          return jsonResponse({ run_id: `run_replay_${sentPayloads.length}` }, 200);
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/runs/run_replay_1/events') {
        // Terminal run replay: initial `run.metadata` has status "done", followed by replayed delta, then EOF without `run.finished`
        const stream = new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(
              encoder.encode(
                'event: run.metadata\r\ndata: {"run_id":"run_replay_1","status":"done","resolved_model":"cloud:xai/grok-4"}\r\n\r\n' +
                  'id: 2\r\nevent: run.delta\r\ndata: {"text":"Replayed reply after metadata"}\r\n\r\n',
              ),
            );
            controller.close();
          },
        });
        return new Response(stream, {
          status: 200,
          headers: { 'Content-Type': 'text/event-stream' },
        });
      }
      if (url.pathname.startsWith('/api/v1/runs/') && url.pathname.endsWith('/events')) {
        return new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              controller.close();
            },
          }),
          { status: 200, headers: { 'Content-Type': 'text/event-stream' } },
        );
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/c/conv_r2'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-chat')).toBeInTheDocument();

    // #4: Upload File A (completes), then attach File B (in-flight), then send -> BOTH files are sent and File A is not uploaded twice
    const fileA = new File(['alpha-content'], 'a.txt', { type: 'text/plain' });
    const fileB = new File(['beta-content'], 'b.txt', { type: 'text/plain' });
    const fileInput = await screen.findByTestId('attach-file-input');
    await user.upload(fileInput, fileA);
    await waitFor(() => expect(blobInitCalls).toHaveLength(1));

    await user.upload(fileInput, fileB);
    await waitFor(() => expect(blobInitCalls).toHaveLength(2));

    await user.type(screen.getByTestId('composer-input'), 'Send both files');
    const sendPromise = user.click(screen.getByTestId('composer-send'));
    secondUploadGate.release?.();
    await sendPromise;

    await waitFor(() => expect(sentPayloads).toHaveLength(1));
    expect(blobInitCalls).toHaveLength(2);
    const imageBlocks = (sentPayloads[0]?.blocks ?? []).filter((b) => b.kind === 'image');
    expect(imageBlocks).toHaveLength(2);
    expect(new Set(imageBlocks.map((b) => b.ref)).size).toBe(2);

    // #1: Replay past initial `run.metadata` ("done") renders replayed delta and cleans up activeRunId on EOF
    expect(await screen.findByText('Replayed reply after metadata')).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId('chat-status-pill')).toHaveTextContent('Ready');
    });

    // Next send without files does NOT leak previous attachments
    await user.type(screen.getByTestId('composer-input'), 'Plain follow-up');
    await user.click(screen.getByTestId('composer-send'));
    await waitFor(() => expect(sentPayloads).toHaveLength(2));
    expect((sentPayloads[1]?.blocks ?? []).filter((b) => b.kind === 'image')).toHaveLength(0);

    // Failed send removes its optimistic user bubble cleanly instead of leaving a phantom message
    failNextMessageSend = true;
    await user.type(screen.getByTestId('composer-input'), 'This turn fails');
    await user.click(screen.getByTestId('composer-send'));
    expect(await screen.findByTestId('chat-action-error')).toBeInTheDocument();
    expect(screen.queryByText('This turn fails')).not.toBeInTheDocument();
  });

  it('AC-R3b: Filters model profiles by user/bot scope, cleans up failed upload state so attachments never leak to plain-text turns, and uses isLoading instead of isPending when disabled', async () => {
    const user = userEvent.setup();
    const sentPayloads: Array<{ blocks?: Array<Record<string, unknown>> }> = [];
    let uploadCallCount = 0;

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
        return jsonResponse({ items: [{ id: 'conv_r3', title: 'R3 Chat' }] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({
          items: [
            {
              id: '01J0PROF000000000000000030',
              name: 'Org Default',
              description: 'Account-wide routing',
              scope: 'account',
              owner_user_id: 'usr_other',
            },
            {
              id: '01J0PROF000000000000000031',
              name: 'Owner Personal',
              description: 'Owned by current user',
              scope: 'user',
              owner_user_id: 'usr_owner',
            },
            {
              id: '01J0PROF000000000000000032',
              name: 'Stranger Personal',
              description: 'Belongs to another user',
              scope: 'user',
              owner_user_id: 'usr_other',
            },
            {
              id: '01J0PROF000000000000000033',
              name: 'Atlas Scoped',
              description: 'Scoped to bot_atlas',
              scope: 'bot',
              owner_user_id: 'usr_other',
              bot_id: 'bot_atlas',
            },
            {
              id: '01J0PROF000000000000000034',
              name: 'Other Bot Scoped',
              description: 'Scoped to bot_other',
              scope: 'bot',
              owner_user_id: 'usr_owner',
              bot_id: 'bot_other',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/blobs/uploads' && input.method === 'POST') {
        uploadCallCount += 1;
        const body = (await input.json()) as { sha256: string; content_type: string };
        // First file succeeds, second file fails both on attach and on send retry
        if (uploadCallCount === 1) {
          return jsonResponse({
            sha256: body.sha256,
            content_type: body.content_type,
            exists: true,
          });
        }
        return jsonResponse({ status: 500, detail: 'blob storage down' }, 500);
      }
      if (url.pathname === '/api/v1/conversations/conv_r3/messages') {
        if (input.method === 'POST') {
          const body = (await input.json()) as { blocks?: Array<Record<string, unknown>> };
          sentPayloads.push(body);
          return jsonResponse({ run_id: `run_r3_${sentPayloads.length}` }, 200);
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname.startsWith('/api/v1/runs/') && url.pathname.endsWith('/events')) {
        return new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              controller.close();
            },
          }),
          { status: 200, headers: { 'Content-Type': 'text/event-stream' } },
        );
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/c/conv_r3'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-chat')).toBeInTheDocument();

    // 1. Scope filtering: only account, own user, and matching bot profiles appear
    await user.click(await screen.findByTestId('model-selector-pill'));
    await user.click(screen.getByTestId('model-mode-profile'));
    await waitFor(() => {
      expect(screen.getAllByTestId('model-profile-pick')).toHaveLength(3);
    });
    const renderedIds = screen
      .getAllByTestId('model-profile-pick')
      .map((el) => el.getAttribute('data-profile-id'));
    expect(renderedIds).toEqual([
      '01J0PROF000000000000000030',
      '01J0PROF000000000000000031',
      '01J0PROF000000000000000033',
    ]);
    await user.click(screen.getByTestId('model-selector-pill'));

    // 2. Partial upload failure: File A succeeds into pendingAttachments, File B fails -> Send fails -> next plain-text send leaks ZERO attachments
    const fileOk = new File(['ok-bytes'], 'ok.txt', { type: 'text/plain' });
    const fileFail = new File(['bad-bytes'], 'fail.txt', { type: 'text/plain' });
    const fileInput = await screen.findByTestId('attach-file-input');

    await user.upload(fileInput, fileOk);
    await waitFor(() => expect(uploadCallCount).toBe(1));

    await user.upload(fileInput, fileFail);
    expect(await screen.findByTestId('chat-action-error')).toBeInTheDocument();

    await user.type(screen.getByTestId('composer-input'), 'Attempt with broken second file');
    await user.click(screen.getByTestId('composer-send'));
    expect(await screen.findByTestId('chat-action-error')).toBeInTheDocument();
    expect(sentPayloads).toHaveLength(0);

    // Subsequent plain-text message MUST NOT inherit `fileOk` from the failed turn
    await user.type(screen.getByTestId('composer-input'), 'Unrelated plain-text message');
    await user.click(screen.getByTestId('composer-send'));
    await waitFor(() => expect(sentPayloads).toHaveLength(1));
    expect((sentPayloads[0]?.blocks ?? []).filter((b) => b.kind === 'image')).toHaveLength(0);
    unmount();

    // 3. Disabled modelProfilesQuery (missing model_profile read/write permission) shows empty message, never stuck on "Loading..."
    const noProfilePermFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_viewer', email: 'viewer@acme.test', name: 'Viewer' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({
          permissions: [
            { obj: 'bot', act: 'read' },
            { obj: 'conversation', act: 'read' },
            { obj: 'conversation', act: 'write' },
            { obj: 'self', act: 'read' },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas') {
        return jsonResponse({ id: 'bot_atlas', name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_r3', title: 'R3 Chat' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_r3/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/c/conv_r3'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: noProfilePermFetch }}
      />,
    );

    await user.click(await screen.findByTestId('model-selector-pill'));
    await user.click(screen.getByTestId('model-mode-profile'));
    const emptyMsg = await screen.findByTestId('model-profiles-empty');
    expect(emptyMsg).toHaveTextContent('No saved model profiles yet.');
    expect(emptyMsg).not.toHaveTextContent('Loading saved model profiles');
  });

  it('AC-R4b: Matches bot-scoped model profiles against canonical bot.id ULID and sends ?bot_id=<ULID> when mounted on a bot-name chat URL (/bots/atlas/c/conv_r4)', async () => {
    const user = userEvent.setup();
    const canonicalBotId = '01J0SEED0000000000000B0T01';
    const modelProfileBotIdQueries: Array<string | null> = [];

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
      if (url.pathname === '/api/v1/bots/atlas') {
        return jsonResponse({ id: canonicalBotId, name: 'atlas', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/atlas/conversations') {
        return jsonResponse({ items: [{ id: 'conv_r4', title: 'Bot-name chat' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_r4/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/model-profiles' && input.method === 'GET') {
        const requestedBotId = url.searchParams.get('bot_id');
        modelProfileBotIdQueries.push(requestedBotId);
        if (requestedBotId !== canonicalBotId) {
          return jsonResponse({ status: 404, code: 'not_found' }, 404);
        }
        return jsonResponse({
          items: [
            {
              id: '01J0PROF000000000000000040',
              name: 'Atlas ULID Scoped',
              description: 'Scoped to canonical Atlas ULID',
              scope: 'bot',
              owner_user_id: 'usr_other',
              bot_id: canonicalBotId,
            },
            {
              id: '01J0PROF000000000000000041',
              name: 'Different Bot ULID',
              description: 'Scoped to another bot',
              scope: 'bot',
              owner_user_id: 'usr_owner',
              bot_id: '01J0SEED0000000000000B0T99',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/model-profiles' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        return jsonResponse(
          {
            id: '01J0PROF000000000000000042',
            name: String(body.name ?? 'Inline saved'),
            description: String(body.description ?? ''),
            instructions: String(body.instructions ?? ''),
            scope: 'user',
            owner_user_id: 'usr_owner',
          },
          201,
        );
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/atlas/c/conv_r4'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    await user.click(await screen.findByTestId('model-selector-pill'));
    await user.click(screen.getByTestId('model-mode-profile'));

    await waitFor(() => {
      const picks = screen.getAllByTestId('model-profile-pick');
      expect(picks.map((el) => el.getAttribute('data-profile-id'))).toEqual([
        '01J0PROF000000000000000040',
      ]);
    });
    expect(modelProfileBotIdQueries).toEqual([canonicalBotId]);
    expect(screen.queryByText('Different Bot ULID')).not.toBeInTheDocument();

    // Saving an inline profile updates the canonical botId query cache so the new profile appears immediately
    await user.type(
      screen.getByTestId('model-profile-custom-input'),
      'Use fast models for quick atlas triage',
    );
    await user.click(screen.getByTestId('model-profile-save-inline'));
    await waitFor(() => {
      const picks = screen.getAllByTestId('model-profile-pick');
      expect(picks.map((el) => el.getAttribute('data-profile-id'))).toEqual([
        '01J0PROF000000000000000040',
        '01J0PROF000000000000000042',
      ]);
    });
  });

  it('AC4 (CR-029): Surfaces named tasks and transcripts, switches transcripts on click, resolves run-backed tasks, and auto-redirects empty auto-created placeholders to populated history', async () => {
    const user = userEvent.setup();
    const scoutId = '01J0SEED0000000000000B0T02';
    const convStub = '01K00000000000000000STUB02';
    const convLeadOld = '01J0SEED000000000000C0NV01';
    const convLead = '01J0SEED000000000000C0NV05';
    const convRadar = '01J0SEED000000000000C0NV06';
    const convOps = '01J0SEED000000000000C0NV04';
    const convDM = '01J0SEED000000000000DMC001';

    const conversationsList: Array<{ id: string; kind: string; title: string }> = [
      { id: convLeadOld, kind: 'direct', title: 'Enterprise Lead Qualification' },
      { id: convLead, kind: 'direct', title: 'Enterprise Lead Qualification' },
      { id: convRadar, kind: 'direct', title: 'Competitor Release Radar' },
      { id: convDM, kind: 'direct_message', title: '{"pair_key":"atlas:scout"}' },
      { id: convStub, kind: 'direct', title: 'Chat with scout' },
    ];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({
          id: '01J0000000000000000B00TADM',
          email: 'admin@hugoai.smldev.net',
          name: 'HuGo Admin',
        });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}`) {
        return jsonResponse({
          id: scoutId,
          name: 'scout',
          models: { main: { engine: 'fake', model: 'fake-smart' } },
          version: 1,
        });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}/conversations`) {
        if (input.method === 'POST') {
          const created = { id: 'conv_explicit_new', kind: 'direct', title: 'New chat' };
          conversationsList.push(created);
          return jsonResponse(created, 201);
        }
        return jsonResponse({
          items: [...conversationsList],
        });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}/tasks`) {
        return jsonResponse({
          items: [
            {
              bot_id: scoutId,
              kind: 'run',
              task_slug: 'enterprise-lead-qualification',
              task_name: 'Enterprise Lead Qualification',
              address: '@scout/enterprise-lead-qualification',
              latest_run_id: '01J0SEED000000000000RVN005',
              status: 'done',
            },
            {
              bot_id: scoutId,
              kind: 'run',
              task_slug: 'competitor-release-radar',
              task_name: 'Competitor Release Radar',
              address: '@scout/competitor-release-radar',
              latest_run_id: '01J0SEED000000000000RVN006',
              status: 'done',
            },
            {
              bot_id: scoutId,
              kind: 'run',
              task_slug: 'source-scan',
              task_name: 'Source Scan',
              address: '@scout/source-scan',
              latest_run_id: '01J0SEED000000000000RVN292',
              status: 'running',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/runs/01J0SEED000000000000RVN005') {
        return jsonResponse({
          id: '01J0SEED000000000000RVN005',
          bot_id: scoutId,
          conversation_id: convLead,
          status: 'done',
        });
      }
      if (url.pathname === '/api/v1/runs/01J0SEED000000000000RVN292') {
        return jsonResponse({
          id: '01J0SEED000000000000RVN292',
          bot_id: scoutId,
          conversation_id: convOps,
          status: 'running',
        });
      }
      if (url.pathname === `/api/v1/conversations/${convStub}/messages`) {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === `/api/v1/conversations/${convRadar}/messages`) {
        return jsonResponse({
          items: [
            { id: 'MSG017', kind: 'user', title: 'Summarize competitor release notes.' },
            { id: 'MSG018', kind: 'tool', title: 'fixture__create_note: note-radar-2026-w02' },
            { id: 'MSG019', kind: 'assistant', title: 'Competitor radar complete across 3 vendors.' },
          ],
        });
      }
      if (url.pathname === `/api/v1/conversations/${convLead}/messages`) {
        return jsonResponse({
          items: [
            { id: 'MSG012', kind: 'user', title: 'Score the top 5 inbound enterprise robotics accounts.' },
            { id: 'MSG013', kind: 'tool', title: 'browser_navigate: loaded 5 enterprise leads' },
            { id: 'MSG014', kind: 'assistant', title: 'Qualified all 5 accounts: Northstar Logistics (94/100).' },
          ],
        });
      }
      if (url.pathname === `/api/v1/conversations/${convOps}/messages`) {
        return jsonResponse({
          items: [
            { id: 'MSG010', kind: 'user', title: 'Welcome to #ops.' },
            { id: 'MSG011', kind: 'assistant', title: 'Atlas is online alongside Scout and Ledger.' },
          ],
        });
      }
      if (url.pathname === '/api/v1/conversations/conv_explicit_new/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: [`/bots/${scoutId}/c/${convStub}`],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    // Auto-redirects away from empty "Chat with scout" placeholder to newest populated transcript (convRadar).
    expect(
      await screen.findByText('Competitor radar complete across 3 vendors.'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('screen-chat')).toHaveAttribute(
      'data-conversation-id',
      convRadar,
    );
    expect(screen.getByTestId('chat-history-panel')).toBeInTheDocument();
    expect(screen.getByTestId('chat-history-count')).toHaveTextContent(
      '3 named tasks · 4 transcripts',
    );
    expect(screen.getByTestId('chat-named-tasks')).toHaveTextContent(
      '@scout/enterprise-lead-qualification',
    );
    // Agent-to-agent direct_message threads must never be shown or selected in human chat switcher.
    expect(screen.queryByTestId(`chat-transcript-${convDM}`)).not.toBeInTheDocument();
    // Named transcripts appear alongside (and ahead of) any "Chat with ..." thread so populated chats are never hidden.
    expect(screen.getByTestId(`chat-transcript-${convStub}`)).toBeInTheDocument();

    // Switching to another named task loads its multi-turn transcript.
    await user.click(screen.getByTestId('chat-task-enterprise-lead-qualification'));
    expect(
      await screen.findByText('Qualified all 5 accounts: Northstar Logistics (94/100).'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('screen-chat')).toHaveAttribute(
      'data-conversation-id',
      convLead,
    );

    // Clicking a task whose conversation title differs resolves via GET /api/v1/runs/{runId}.
    await user.click(screen.getByTestId('chat-task-source-scan'));
    expect(
      await screen.findByText('Atlas is online alongside Scout and Ledger.'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('screen-chat')).toHaveAttribute(
      'data-conversation-id',
      convOps,
    );

    // Switching back via the Transcripts strip works immediately.
    await user.click(screen.getByTestId(`chat-transcript-${convRadar}`));
    expect(
      await screen.findByText('Competitor radar complete across 3 vendors.'),
    ).toBeInTheDocument();

    // Explicitly clicking conv-new stays on the new empty conversation AND updates the switcher cache immediately.
    await user.click(screen.getByTestId('conv-new'));
    expect(await screen.findByTestId('message-list-empty')).toBeInTheDocument();
    expect(screen.getByTestId('screen-chat')).toHaveAttribute(
      'data-conversation-id',
      'conv_explicit_new',
    );
    expect(await screen.findByTestId('chat-transcript-conv_explicit_new')).toBeInTheDocument();
    expect(screen.getByTestId('chat-history-count')).toHaveTextContent(
      '3 named tasks · 5 transcripts',
    );
  });

  it('AC4b (CR-029): does not auto-redirect unknown/unlisted conversations and cancels stale run lookups on fast switch', async () => {
    const user = userEvent.setup();
    const scoutId = '01J0SEED0000000000000B0T02';
    const convUnlisted = '01J0SEED000000000000C0NV99';
    const convLead = '01J0SEED000000000000C0NV05';
    const convRadar = '01J0SEED000000000000C0NV06';
    const convOps = '01J0SEED000000000000C0NV04';

    const slowRunControl: { resolve?: (resp: Response) => void } = {};
    let slowRunAborted = false;

    const stubFetch = vi.fn(async (input: Request, init?: RequestInit): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      const signal = init?.signal ?? input.signal;
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({
          id: '01J0000000000000000B00TADM',
          email: 'admin@hugoai.smldev.net',
          name: 'HuGo Admin',
        });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}`) {
        return jsonResponse({
          id: scoutId,
          name: 'scout',
          models: { main: { engine: 'fake', model: 'fake-smart' } },
          version: 1,
        });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}/conversations`) {
        return jsonResponse({
          items: [
            { id: convLead, bot_id: scoutId, kind: 'direct', title: 'Enterprise Lead Qualification' },
            { id: convRadar, bot_id: scoutId, kind: 'direct', title: 'Competitor Release Radar' },
          ],
        });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}/tasks`) {
        return jsonResponse({
          items: [
            {
              bot_id: scoutId,
              kind: 'run',
              task_slug: 'source-scan',
              task_name: 'Source Scan',
              address: '@scout/source-scan',
              latest_run_id: '01J0SEED000000000000RVNSLW',
              status: 'running',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/runs/01J0SEED000000000000RVNSLW') {
        return new Promise<Response>((resolve, reject) => {
          slowRunControl.resolve = resolve;
          signal?.addEventListener('abort', () => {
            slowRunAborted = true;
            reject(new DOMException('Aborted', 'AbortError'));
          });
        });
      }
      if (url.pathname === `/api/v1/conversations/${convUnlisted}/messages`) {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === `/api/v1/conversations/${convRadar}/messages`) {
        return jsonResponse({
          items: [
            { id: 'MSG019', kind: 'assistant', title: 'Competitor radar complete across 3 vendors.' },
          ],
        });
      }
      if (url.pathname === `/api/v1/conversations/${convOps}/messages`) {
        return jsonResponse({
          items: [{ id: 'MSG011', kind: 'assistant', title: 'Stale run destination.' }],
        });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: [`/bots/${scoutId}/c/${convUnlisted}`],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    // Must NOT hijack an empty conversation that is absent from conversationsQuery cache.
    expect(await screen.findByTestId('message-list-empty')).toBeInTheDocument();
    expect(screen.getByTestId('screen-chat')).toHaveAttribute(
      'data-conversation-id',
      convUnlisted,
    );

    // Start slow run lookup for @scout/source-scan, then immediately click convRadar instead.
    await user.click(screen.getByTestId('chat-task-source-scan'));
    await waitFor(() => expect(slowRunControl.resolve).toBeDefined());
    await user.click(screen.getByTestId(`chat-transcript-${convRadar}`));

    expect(
      await screen.findByText('Competitor radar complete across 3 vendors.'),
    ).toBeInTheDocument();
    expect(slowRunAborted).toBe(true);

    // Even if the slow promise resolves late, it must not yank the user to convOps.
    slowRunControl.resolve?.(
      jsonResponse({
        id: '01J0SEED000000000000RVNSLW',
        bot_id: scoutId,
        conversation_id: convOps,
        status: 'running',
      }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('screen-chat')).toHaveAttribute(
        'data-conversation-id',
        convRadar,
      );
    });
    expect(screen.queryByText('Stale run destination.')).not.toBeInTheDocument();
  });

  it('AC4c (CR-029): preserves placeholder chat after sending and routes DM/channel task runs via conversation lookup', async () => {
    const user = userEvent.setup();
    const scoutId = '01J0SEED0000000000000B0T02';
    const convStub = '01K00000000000000000STUB02';
    const convRadar = '01J0SEED000000000000C0NV06';
    const convChannel = '01J0SEED000000000000C0NV04';
    const channelId = '01J0SEED0000000000000CH001';
    const convPeerDM = '01J0SEED000000000000DMC002';

    const convListControl: { resolve?: (resp: Response) => void } = {};

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({
          id: '01J0000000000000000B00TADM',
          email: 'admin@hugoai.smldev.net',
          name: 'HuGo Admin',
        });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}`) {
        return jsonResponse({
          id: scoutId,
          name: 'scout',
          models: { main: { engine: 'fake', model: 'fake-smart' } },
          version: 1,
        });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}/conversations`) {
        return new Promise<Response>((resolve) => {
          convListControl.resolve = resolve;
        });
      }
      if (url.pathname === `/api/v1/bots/${scoutId}/tasks`) {
        return jsonResponse({
          items: [
            {
              bot_id: scoutId,
              kind: 'run',
              task_slug: 'ops-channel-task',
              task_name: 'Ops Channel Task',
              address: '@scout/ops-channel-task',
              latest_run_id: '01J0SEED000000000000RVNCHN',
              status: 'done',
            },
            {
              bot_id: scoutId,
              kind: 'run',
              task_slug: 'peer-dm-task',
              task_name: 'Peer DM Task',
              address: '@scout/peer-dm-task',
              latest_run_id: '01J0SEED000000000000RVNDM2',
              status: 'done',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/runs/01J0SEED000000000000RVNCHN') {
        return jsonResponse({
          id: '01J0SEED000000000000RVNCHN',
          bot_id: scoutId,
          conversation_id: convChannel,
          status: 'done',
        });
      }
      if (url.pathname === '/api/v1/runs/01J0SEED000000000000RVNDM2') {
        return jsonResponse({
          id: '01J0SEED000000000000RVNDM2',
          bot_id: scoutId,
          conversation_id: convPeerDM,
          status: 'done',
        });
      }
      if (url.pathname === `/api/v1/conversations/${convChannel}`) {
        return jsonResponse({
          id: convChannel,
          channel_id: channelId,
          kind: 'channel',
          title: 'ops',
        });
      }
      if (url.pathname === `/api/v1/conversations/${convPeerDM}`) {
        return jsonResponse({
          id: convPeerDM,
          bot_id: '01J0SEED0000000000000B0T01',
          kind: 'direct_message',
          title: '@atlas <-> @scout',
        });
      }
      if (url.pathname === `/api/v1/conversations/${convStub}/messages`) {
        if (input.method === 'POST') {
          return jsonResponse({ id: 'MSG_SENT_1', run_id: 'RUN_SENT_1' }, 202);
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname === `/api/v1/conversations/${convRadar}/messages`) {
        return jsonResponse({
          items: [{ id: 'MSG019', kind: 'assistant', title: 'Other radar transcript.' }],
        });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: [`/bots/${scoutId}/c/${convStub}`],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    // Send a message while conversationsQuery is still pending.
    const inputEl = await screen.findByTestId('composer-input');
    await user.type(inputEl, 'Keep me in this placeholder chat');
    await user.click(screen.getByTestId('composer-send'));
    expect(await screen.findByText('Keep me in this placeholder chat')).toBeInTheDocument();

    // Now conversationsQuery settles with a populated transcript AND convStub placeholder.
    await waitFor(() => expect(convListControl.resolve).toBeDefined());
    convListControl.resolve?.(
      jsonResponse({
        items: [
          { id: convRadar, bot_id: scoutId, kind: 'direct', title: 'Competitor Release Radar' },
          { id: convStub, bot_id: scoutId, kind: 'direct', title: 'Chat with scout' },
        ],
      }),
    );

    // Auto-redirect must NOT hijack the active conversation where the user just sent a message.
    expect(await screen.findByTestId(`chat-transcript-${convRadar}`)).toBeInTheDocument();
    expect(screen.getByTestId('screen-chat')).toHaveAttribute('data-conversation-id', convStub);
    expect(screen.getByText('Keep me in this placeholder chat')).toBeInTheDocument();

    // Clicking a channel-backed named task routes to /channels/{channelId} via GET /api/v1/conversations/{id}.
    await user.click(screen.getByTestId('chat-task-ops-channel-task'));
    await waitFor(() => {
      expect(history.location.pathname).toBe(`/channels/${channelId}`);
    });

    // Navigate back and verify a peer DM task routes to /bots/{botId}/dms/{dmId}.
    history.push(`/bots/${scoutId}/c/${convStub}`);
    await user.click(await screen.findByTestId('chat-task-peer-dm-task'));
    await waitFor(() => {
      expect(history.location.pathname).toBe(`/bots/${scoutId}/dms/${convPeerDM}`);
    });
  });
});
