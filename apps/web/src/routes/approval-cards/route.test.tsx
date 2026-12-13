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
  type AuthUser,
  type PermissionCheck,
} from '../../app';
import { ApprovalCardsScreen } from './route';
import type { DiscoveredIntegrationRecord, SignInRequestRecord } from './queries';

const OWNER_USER: AuthUser = {
  id: '01J0SEED00000000000000U001',
  email: 'owner@acme.test',
  name: 'Acme Owner',
  accountId: '01J0000000000000000000ACME',
};

const VIEWER_USER: AuthUser = {
  id: '01J0SEED00000000000000U004',
  email: 'viewer@acme.test',
  name: 'Acme Viewer',
  accountId: '01J0000000000000000000ACME',
};

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'approval', act: 'read' },
  { obj: 'approval', act: 'answer' },
  { obj: 'computer', act: 'read' },
  { obj: 'policy', act: 'admin' },
  { obj: 'signin', act: 'write' },
  { obj: 'sign_in', act: 'read' },
  { obj: 'sign_in', act: 'write' },
  { obj: 'integration_policy', act: 'write' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'approval', act: 'read' },
  { obj: 'sign_in', act: 'read' },
  { obj: 'integration_policy', act: 'read' },
];

function renderApprovalCards(options: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly PermissionCheck[];
  user?: AuthUser;
  botId?: string;
  conversationId?: string;
  approvalId?: string;
  discoveredIntegrations?: readonly DiscoveredIntegrationRecord[];
  initialSignInRequests?: readonly SignInRequestRecord[];
  onNavigate?: (to: string) => void;
}) {
  const bundle = createHugoApiClient({ fetch: options.fetchImpl, allowCookieRefresh: false });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: options.user ?? OWNER_USER,
      permissions: new Set(
        (options.permissions ?? OWNER_PERMS).map((p) => `${p.obj}:${p.act}`),
      ),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth} autoLoad={false}>
          <ApprovalCardsScreen
            botId={options.botId ?? '01J0SEED0000000000000B0T01'}
            conversationId={options.conversationId ?? '01J0SEED000000000000C0NV01'}
            approvalId={options.approvalId}
            discoveredIntegrations={options.discoveredIntegrations}
            initialSignInRequests={options.initialSignInRequests}
            onNavigate={options.onNavigate}
          />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('WEB-APPROVAL-CARDS (S04) approval, question, MFA, routine batch, and discovery cards', () => {
  it('AC1: renders loading, empty, error with retry, ready, and offline states with text status labels', async () => {
    const user = userEvent.setup();

    // 1. Loading -> Empty state
    let resolvePending!: (res: Response) => void;
    const pendingFetch = vi.fn(
      (req: Request) =>
        new Promise<Response>((resolve) => {
          const url = new URL(req.url, 'http://localhost');
          if (url.pathname === '/api/v1/approvals') {
            resolvePending = resolve;
            return;
          }
          resolve(new Response(JSON.stringify({ items: [] }), { status: 200 }));
        }),
    );

    const { unmount } = renderApprovalCards({ fetchImpl: pendingFetch });
    expect(screen.getByTestId('screen-approval-cards')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();

    await act(async () => {
      resolvePending(
        new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      );
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    expect(screen.getByText('All caught up')).toBeInTheDocument();
    unmount();

    // 2. Error -> Retry -> Ready state
    let attempts = 0;
    const flakyFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/approvals') {
        attempts += 1;
        if (attempts === 1) {
          return new Response(JSON.stringify({ detail: 'Database temporarily unavailable' }), {
            status: 500,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(
          JSON.stringify({
            items: [
              {
                id: '01J0SEED000000000000APR001',
                kind: 'send',
                summary: 'Send Q3 summary email to ops@acme.test',
                status: 'open',
                detail: {
                  bot_id: '01J0SEED0000000000000B0T01',
                  conversation_id: '01J0SEED000000000000C0NV01',
                },
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    const { unmount: unmountFlaky } = renderApprovalCards({ fetchImpl: flakyFetch });
    const retryBtn = await screen.findByTestId('approval-cards-retry');
    expect(screen.getByText('Database temporarily unavailable')).toBeInTheDocument();
    await user.click(retryBtn);
    expect(await screen.findByTestId('approval-card')).toBeInTheDocument();
    expect(screen.getByText('1 open approval')).toBeInTheDocument();
    unmountFlaky();

    // 3. Offline state when network is offline and API fails with 503 bot_offline
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    const offlineFetch = vi.fn(async () =>
      new Response(JSON.stringify({ code: 'bot_offline', detail: 'Bot is offline' }), {
        status: 503,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    renderApprovalCards({ fetchImpl: offlineFetch });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC2: exercises approval-allow-once, approval-allow-conversation, approval-allow-always, and approval-deny with Idempotency-Key and visible results', async () => {
    const user = userEvent.setup();
    const answers = ['allow_once', 'allow_conversation', 'allow_always', 'deny'] as const;
    const testIdByAnswer: Record<(typeof answers)[number], string> = {
      allow_once: 'approval-allow-once',
      allow_conversation: 'approval-allow-conversation',
      allow_always: 'approval-allow-always',
      deny: 'approval-deny',
    };
    const expectedTextByAnswer: Record<(typeof answers)[number], string> = {
      allow_once: 'Allowed once — run continues.',
      allow_conversation: 'Allowed for this conversation — run continues.',
      allow_always: 'Always allowed — policy rule saved and run continues.',
      deny: 'Denied — bot was told no.',
    };

    for (const answer of answers) {
      const requests: Array<{ path: string; idempotencyKey: string | null; body: unknown }> = [];
      const stubFetch = vi.fn(async (req: Request) => {
        const url = new URL(req.url, 'http://localhost');
        if (url.pathname === '/api/v1/approvals') {
          return new Response(
            JSON.stringify({
              items: [
                {
                  id: `apr_${answer}`,
                  kind: 'send',
                  summary: `Send email (${answer})`,
                  status: 'open',
                  detail: {
                    bot_id: '01J0SEED0000000000000B0T01',
                    conversation_id: '01J0SEED000000000000C0NV01',
                  },
                },
              ],
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.pathname === `/api/v1/approvals/apr_${answer}/answer`) {
          const body = await req.json();
          requests.push({
            path: url.pathname,
            idempotencyKey: req.headers.get('Idempotency-Key'),
            body,
          });
          return new Response(
            JSON.stringify({ id: `apr_${answer}`, status: 'answered', answer }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(JSON.stringify({ items: [] }), { status: 200 });
      });

      const { unmount } = renderApprovalCards({ fetchImpl: stubFetch });
      const btn = await screen.findByTestId(testIdByAnswer[answer]);
      await user.click(btn);

      expect(await screen.findByTestId('approval-outcome-banner')).toHaveTextContent(
        expectedTextByAnswer[answer],
      );
      if (answer === 'allow_conversation') {
        expect(screen.getByTestId('approval-grant-banner')).toHaveTextContent(
          'Conversation grant active for send.',
        );
      }
      expect(requests).toHaveLength(1);
      expect(requests[0]?.idempotencyKey).toMatch(/^approval-answer-/);
      expect(requests[0]?.body).toEqual({ answer });
      unmount();
    }
  });

  it('AC3: handles 403 forbidden on answerApproval with visible error and re-enables actions without unhandled errors', async () => {
    const user = userEvent.setup();
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/approvals') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'apr_403',
                kind: 'pay',
                summary: 'Charge $49 USD',
                status: 'open',
                detail: {
                  bot_id: '01J0SEED0000000000000B0T01',
                  conversation_id: '01J0SEED000000000000C0NV01',
                },
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/approvals/apr_403/answer') {
        return new Response(
          JSON.stringify({
            status: 403,
            code: 'forbidden',
            detail: 'Approval answer requires approval:answer capability.',
          }),
          { status: 403, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    renderApprovalCards({ fetchImpl: stubFetch });
    const allowBtn = await screen.findByTestId('approval-allow-once');
    await user.click(allowBtn);

    expect(await screen.findByTestId('card-error')).toHaveTextContent(
      'Approval answer requires approval:answer capability.',
    );
    expect(allowBtn).not.toBeDisabled();
  });

  it('AC4: viewer@acme.test sees view-only status and mutating actions are disabled per getMyPermissions', async () => {
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/approvals') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'apr_viewer',
                kind: 'send',
                summary: 'Send status digest',
                status: 'open',
                detail: {
                  origin: 'routine',
                  routine_name: 'My Morning Routine',
                  bot_id: '01J0SEED0000000000000B0T01',
                  conversation_id: '01J0SEED000000000000C0NV01',
                },
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    renderApprovalCards({
      fetchImpl: stubFetch,
      user: VIEWER_USER,
      permissions: VIEWER_PERMS,
      initialSignInRequests: [
        {
          id: 'sir_mfa_1',
          site: 'apple.com',
          status: 'pending',
          reason: 'Enter 6-digit verification code',
        },
      ],
      discoveredIntegrations: [
        {
          id: 'disc_1',
          domain: 'linear.app',
          connector_kind: 'mcp',
          trust_tier: 'verified',
          status: 'discovered',
        },
      ],
    });

    expect(await screen.findByTestId('approval-readonly-pill')).toHaveTextContent('View-only');
    expect(await screen.findByTestId('approval-allow-once')).toBeDisabled();
    expect(screen.getByTestId('approval-allow-conversation')).toBeDisabled();
    expect(screen.queryByTestId('approval-allow-always')).not.toBeInTheDocument();
    expect(screen.getByTestId('approval-deny')).toBeDisabled();
    expect(screen.getByTestId('routine-batch-approve')).toBeDisabled();
    expect(screen.getByTestId('mfa-code-submit')).toBeDisabled();
    expect(screen.getByTestId('discovery-use-mcp')).toBeDisabled();
    expect(screen.getByTestId('discovery-deny-browser')).toBeDisabled();
    expect(screen.getByTestId('discovery-browser-once')).toBeDisabled();
  });

  it('AC-CR009-1: exercises masked MFA quick-entry, batched routine approval bundle, and discovered Digital MCP consent (including deny_and_force_browser)', async () => {
    const user = userEvent.setup();
    const calls: Array<{ method: string; path: string; body: unknown; idempotencyKey: string | null }> = [];
    const navigated: string[] = [];

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/approvals') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'apr_rtn_1',
                kind: 'send',
                summary: 'Send Slack morning digest',
                status: 'open',
                detail: {
                  origin: 'routine',
                  routine_name: 'My Morning Routine',
                  bot_id: '01J0SEED0000000000000B0T01',
                  conversation_id: '01J0SEED000000000000C0NV01',
                },
              },
              {
                id: 'apr_rtn_2',
                kind: 'change',
                summary: 'Update calendar hold',
                status: 'open',
                detail: {
                  origin: 'routine',
                  routine_name: 'My Morning Routine',
                  bot_id: '01J0SEED0000000000000B0T01',
                  conversation_id: '01J0SEED000000000000C0NV01',
                },
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname.endsWith('/answer')) {
        const body = await req.json();
        calls.push({
          method: req.method,
          path: url.pathname,
          body,
          idempotencyKey: req.headers.get('Idempotency-Key'),
        });
        return new Response(JSON.stringify({ status: 'answered', answer: 'allow_once' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_mfa_1/mfa-code') {
        const body = await req.json();
        calls.push({
          method: req.method,
          path: url.pathname,
          body,
          idempotencyKey: req.headers.get('Idempotency-Key'),
        });
        return new Response(
          JSON.stringify({
            request_id: 'sir_mfa_1',
            strategy: 'hitl_quick_entry',
            accepted: true,
            attempt: 1,
            attempts_remaining: 2,
            expires_at: '2026-12-13T04:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_mfa_1/take-over') {
        calls.push({
          method: req.method,
          path: url.pathname,
          body: await req.json(),
          idempotencyKey: req.headers.get('Idempotency-Key'),
        });
        return new Response(
          JSON.stringify({
            id: 'sir_mfa_1',
            computer_id: '01J0SEED000000000000CMP001',
            status: 'taken_over',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/integrations/discover/disc_linear:decide') {
        const body = await req.json();
        calls.push({
          method: req.method,
          path: url.pathname,
          body,
          idempotencyKey: req.headers.get('Idempotency-Key'),
        });
        return new Response(
          JSON.stringify({
            integration: {
              id: 'disc_linear',
              domain: 'linear.app',
              connector_kind: 'mcp',
              trust_tier: 'verified',
              status: 'denied',
            },
            policy: {
              id: 'pol_1',
              domain: 'linear.app',
              routing_mode: 'force_browser',
              denied_connectors: ['disc_linear'],
              approved_connectors: [],
              updated_at: '2026-12-13T03:00:00Z',
            },
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    renderApprovalCards({
      fetchImpl: stubFetch,
      initialSignInRequests: [
        {
          id: 'sir_mfa_1',
          site: 'apple.com',
          computer_id: '01J0SEED000000000000CMP001',
          status: 'pending',
          reason: 'Two-factor code required',
        },
      ],
      discoveredIntegrations: [
        {
          id: 'disc_linear',
          domain: 'linear.app',
          connector_kind: 'mcp',
          trust_tier: 'verified',
          discovery_source: 'well_known',
          endpoint_url: 'https://mcp.linear.app/sse',
          status: 'discovered',
        },
      ],
      onNavigate: (to) => navigated.push(to),
    });

    // 1. Batched Routine Approval Bundle
    const batchBtn = await screen.findByTestId('routine-batch-approve');
    await user.click(batchBtn);
    expect(await screen.findByTestId('routine-batch-result')).toHaveTextContent(
      'Approved 2 batched routine action(s).',
    );
    const batchAnswerCalls = calls.filter((c) => c.path.endsWith('/answer'));
    expect(batchAnswerCalls).toHaveLength(2);
    expect(batchAnswerCalls[0]?.idempotencyKey).not.toBe(batchAnswerCalls[1]?.idempotencyKey);

    // 2. Masked 6-digit MFA Quick-Entry (never retains code in DOM after submit)
    const mfaInput = screen.getByTestId('mfa-code-input');
    expect(mfaInput).toHaveAttribute('type', 'password');
    await user.type(mfaInput, '482910');
    await user.click(screen.getByTestId('mfa-code-submit'));
    expect(await screen.findByTestId('mfa-code-result')).toHaveTextContent(
      'Verification code submitted via hitl_quick_entry',
    );
    expect(mfaInput).toHaveValue('');
    expect(screen.getByTestId('mfa-quick-entry-card')).not.toHaveTextContent('482910');

    // Takeover escalation fallback
    await user.click(screen.getByTestId('mfa-takeover-fallback'));
    expect(await screen.findByTestId('mfa-takeover-status')).toHaveTextContent(
      'Escalated to live browser takeover.',
    );
    expect(navigated).toContain('/computers/01J0SEED000000000000CMP001/live');

    // 3. Discovered Digital MCP Consent -> Deny & Force Browser
    await user.click(screen.getByTestId('discovery-deny-browser'));
    expect(await screen.findByTestId('discovery-decision-result')).toHaveTextContent(
      'Denied — domain pinned to Browser MCP (force_browser).',
    );
    const discoveryCall = calls.find(
      (c) => c.path === '/api/v1/integrations/discover/disc_linear:decide',
    );
    expect(discoveryCall?.body).toEqual({
      decision: 'deny_and_force_browser',
      bot_id: '01J0SEED0000000000000B0T01',
    });
  });

  it('AC-CR009-2: exercises discovery-use-mcp, discovery-browser-once, and QuestionCard answers', async () => {
    const user = userEvent.setup();
    const decisions: Array<{ path: string; decision: string }> = [];

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/approvals') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'q_card_1',
                kind: 'change',
                summary: 'Which export format do you want?',
                status: 'open',
                detail: {
                  bot_id: '01J0SEED0000000000000B0T01',
                  conversation_id: '01J0SEED000000000000C0NV01',
                  question: {
                    id: 'q_card_1',
                    kind: 'ask_user',
                    prompt: 'Choose CSV or JSON export.',
                    choices: ['CSV', 'JSON'],
                  },
                },
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/approvals/q_card_1/answer') {
        return new Response(JSON.stringify({ id: 'q_card_1', status: 'answered' }), { status: 200 });
      }
      if (url.pathname.startsWith('/api/v1/integrations/discover/')) {
        const body = (await req.json()) as { decision: string };
        decisions.push({ path: url.pathname, decision: body.decision });
        return new Response(
          JSON.stringify({
            integration: {
              id: 'disc',
              domain: 'example.test',
              connector_kind: 'mcp',
              trust_tier: 'verified',
              status: body.decision === 'approve' ? 'approved' : 'denied',
            },
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    renderApprovalCards({
      fetchImpl: stubFetch,
      discoveredIntegrations: [
        {
          id: 'disc_approve',
          domain: 'notion.so',
          connector_kind: 'mcp',
          trust_tier: 'verified',
          status: 'discovered',
        },
        {
          id: 'disc_once',
          domain: 'airtable.com',
          connector_kind: 'mcp',
          trust_tier: 'community',
          status: 'discovered',
        },
      ],
    });

    await user.click(await screen.findByTestId('question-choice-0'));
    expect(await screen.findByTestId('question-outcome-banner')).toHaveTextContent(
      'Answer recorded for question q_card_1.',
    );

    const approveBtns = screen.getAllByTestId('discovery-use-mcp');
    await user.click(approveBtns[0]!);
    const onceBtns = screen.getAllByTestId('discovery-browser-once');
    await user.click(onceBtns[1]!);

    await waitFor(() => {
      expect(decisions).toEqual([
        { path: '/api/v1/integrations/discover/disc_approve:decide', decision: 'approve' },
        { path: '/api/v1/integrations/discover/disc_once:decide', decision: 'deny' },
      ]);
    });
  });

  it('AC6: renders error state with retry into empty state and explicit text status labels', async () => {
    const user = userEvent.setup();
    let failFirst = true;
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/approvals') {
        if (failFirst) {
          failFirst = false;
          return new Response(JSON.stringify({ detail: 'Internal error loading approvals.' }), {
            status: 500,
          });
        }
        return new Response(JSON.stringify({ items: [] }), { status: 200 });
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    const { container } = renderApprovalCards({ fetchImpl: stubFetch });
    const retryBtn = await screen.findByTestId('approval-cards-retry');
    expect(container.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);
    await waitFor(() => {
      expect(container.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
  });

  it('R1(#9, #10, #11, #12, #14, Opus §3): enforces read-only request_secret, strict conversation filtering, single question card using approval.id, split MFA/takeover permissions, and domain-less MFA submit', async () => {
    const user = userEvent.setup();
    const postCalls: Array<{ path: string; body: unknown }> = [];
    const getPaths: string[] = [];

    // #10: Conversation with zero matching approvals stays empty (no cross-conversation/bot bleed)
    const otherConvFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/approvals') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'apr_other_conv',
                kind: 'send',
                summary: 'Belongs to another conversation',
                status: 'open',
                detail: {
                  bot_id: '01J0SEED0000000000000B0T01',
                  conversation_id: '01J0SEED000000000000C0NV99',
                },
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });
    const { unmount: unmountOther } = renderApprovalCards({ fetchImpl: otherConvFetch });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    expect(screen.queryByText('Belongs to another conversation')).not.toBeInTheDocument();
    unmountOther();

    // #9 + #11: Question approvals render ONCE (never duplicated as ApprovalCard), request_secret is read-only,
    // ask_user answers with approval.id (NOT detail.question.id)
    const questionFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      getPaths.push(url.pathname);
      if (url.pathname === '/api/v1/approvals') {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'apr_secret_1',
                kind: 'change',
                summary: 'Provide API key',
                status: 'open',
                detail: {
                  conversation_id: '01J0SEED000000000000C0NV01',
                  question: {
                    id: 'q_secret_nested',
                    kind: 'request_secret',
                    prompt: 'Enter Stripe production key',
                  },
                },
              },
              {
                id: 'apr_ask_real_id',
                kind: 'change',
                summary: 'Pick environment',
                status: 'open',
                detail: {
                  conversation_id: '01J0SEED000000000000C0NV01',
                  question: {
                    id: 'q_nested_different_id',
                    kind: 'ask_user',
                    prompt: 'Deploy to staging or prod?',
                    choices: ['Staging', 'Prod'],
                  },
                },
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (req.method === 'POST') {
        postCalls.push({ path: url.pathname, body: await req.json() });
        if (url.pathname.endsWith('/mfa-code')) {
          return new Response(
            JSON.stringify({
              request_id: 'sir_approver_1',
              strategy: 'hitl_quick_entry',
              accepted: true,
              attempt: 1,
              attempts_remaining: 2,
              expires_at: '2026-12-13T04:00:00Z',
            }),
            { status: 200 },
          );
        }
        return new Response(JSON.stringify({ id: 'apr_ask_real_id', status: 'answered' }), {
          status: 200,
        });
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    // #12: Approver role has approval:read/answer + signin:write, NO sign_in:read/write, NO computer:read
    renderApprovalCards({
      fetchImpl: questionFetch,
      permissions: [
        { obj: 'approval', act: 'read' },
        { obj: 'approval', act: 'answer' },
        { obj: 'signin', act: 'write' },
      ],
      initialSignInRequests: [
        {
          id: 'sir_approver_1',
          site: 'https://id.acme.test:8443/login?next=/home',
          computer_id: '01J0SEED000000000000CMP001',
          status: 'pending',
        },
      ],
    });

    // #11: Zero duplicate ApprovalCards rendered for question-bearing approvals
    expect(await screen.findByTestId('question-secret-readonly')).toHaveTextContent(
      'Enter this secret in the HUGO desktop app.',
    );
    expect(screen.queryByTestId('approval-card')).not.toBeInTheDocument();
    expect(screen.queryByTestId('question-input')).not.toBeInTheDocument();

    // #11 + Opus §3: Answering ask_user POSTs to approval.id ('apr_ask_real_id'), NOT detail.question.id
    await user.click(screen.getByTestId('question-choice-0'));
    await waitFor(() => {
      expect(screen.getByTestId('question-card-answered')).toBeInTheDocument();
    });
    expect(postCalls).toContainEqual({
      path: '/api/v1/approvals/apr_ask_real_id/answer',
      body: { answer: 'allow_once', note: 'Staging' },
    });

    // #12 + #14: Approver can submit MFA code (omitting domain & challenge_id), takeover fallback is disabled,
    // and GET /api/v1/sign-in-requests was never called without sign_in:read
    expect(screen.getByTestId('mfa-takeover-fallback')).toBeDisabled();
    await user.type(screen.getByTestId('mfa-code-input'), '123456');
    await user.click(screen.getByTestId('mfa-code-submit'));
    expect(await screen.findByTestId('mfa-code-result')).toBeInTheDocument();
    expect(postCalls).toContainEqual({
      path: '/api/v1/sign-in-requests/sir_approver_1/mfa-code',
      body: { code: '123456' },
    });
    expect(getPaths).not.toContain('/api/v1/sign-in-requests');
  });
});
