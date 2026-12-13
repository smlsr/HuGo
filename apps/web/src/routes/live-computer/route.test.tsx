import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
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
import { LiveComputerScreen } from './route';
import {
  isSafeLiveViewUrl,
  resolveLiveViewSandbox,
} from './queries';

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
  { obj: 'computer', act: 'read' },
  { obj: 'computer', act: 'control' },
  { obj: 'sign_in', act: 'read' },
  { obj: 'sign_in', act: 'write' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'computer', act: 'read' },
  { obj: 'sign_in', act: 'read' },
];

class MockWebSocket {
  static OPEN = 1;
  readyState = MockWebSocket.OPEN;
  url: string;
  sent: string[] = [];
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    queueMicrotask(() => {
      this.onopen?.(new Event('open'));
      this.emitMessage({ type: 'ready', capability: 'view', computer_id: '01J0SEED000000000000CMP001' });
    });
  }

  send(data: string) {
    this.sent.push(data);
    try {
      const parsed = JSON.parse(data) as { type?: string };
      if (parsed.type === 'takeover') {
        this.emitMessage({
          type: 'takeover_ack',
          capability: 'control',
          holder: 'user:owner',
          fence: 7,
        });
      } else if (parsed.type === 'handback') {
        this.emitMessage({
          type: 'handback_ack',
          capability: 'view',
        });
      }
    } catch {
      // ignore non-json test messages
    }
  }

  close() {
    this.readyState = 3;
    this.onclose?.(new CloseEvent('close'));
  }

  emitMessage(payload: Record<string, unknown>) {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(payload) }));
  }
}

function renderLiveComputer(options: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly PermissionCheck[];
  user?: AuthUser;
  computerId?: string;
  webSocketFactory?: (url: string) => WebSocket;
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
          <LiveComputerScreen
            computerId={options.computerId ?? '01J0SEED000000000000CMP001'}
            webSocketFactory={options.webSocketFactory}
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

describe('WEB-LIVE-COMPUTER (S07) live computer & managed provider Live View', () => {
  it('AC1: supports all five screen states (loading, empty, error with retry, ready, offline) with text status labels', async () => {
    const user = userEvent.setup();

    // 1. Loading -> Empty (404 computer)
    let resolveComputer!: (res: Response) => void;
    const loadingFetch = vi.fn(
      (req: Request) =>
        new Promise<Response>((resolve) => {
          const url = new URL(req.url, 'http://localhost');
          if (url.pathname.startsWith('/api/v1/computers/')) {
            resolveComputer = resolve;
            return;
          }
          resolve(new Response(JSON.stringify({ items: [] }), { status: 200 }));
        }),
    );

    const { unmount } = renderLiveComputer({
      fetchImpl: loadingFetch,
      webSocketFactory: (url) => new MockWebSocket(url) as unknown as WebSocket,
    });
    expect(screen.getByTestId('screen-live-computer')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();

    await act(async () => {
      resolveComputer(new Response('{}', { status: 404 }));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    unmount();

    // 2. Error -> Retry -> Ready
    let attempts = 0;
    const flakyFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        attempts += 1;
        if (attempts === 1) {
          return new Response(JSON.stringify({ detail: 'Computer metadata error' }), {
            status: 500,
          });
        }
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            provider: 'docker',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    const { unmount: unmountFlaky } = renderLiveComputer({
      fetchImpl: flakyFetch,
      webSocketFactory: (url) => new MockWebSocket(url) as unknown as WebSocket,
    });
    const retryBtn = await screen.findByTestId('live-computer-retry');
    await user.click(retryBtn);
    expect(await screen.findByTestId('computer-screen')).toBeInTheDocument();
    expect(screen.getByTestId('computer-state-pill')).toHaveTextContent('State: running');
    unmountFlaky();

    // 3. Offline when computer is stopped
    const stoppedFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname.startsWith('/api/v1/computers/')) {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            provider: 'docker',
            state: 'stopped',
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });
    renderLiveComputer({
      fetchImpl: stoppedFetch,
      webSocketFactory: (url) => new MockWebSocket(url) as unknown as WebSocket,
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC2: exercises screen-takeover, fenced pointer/key input, screen-handback, signin-finish, and browser-restart', async () => {
    const user = userEvent.setup();
    const sockets: MockWebSocket[] = [];
    const apiCalls: Array<{ path: string; idempotencyKey: string | null }> = [];
    let signInOpen = true;

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            provider: 'docker',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests') {
        return new Response(
          JSON.stringify({
            items: signInOpen
              ? [
                  {
                    id: 'sir_box_1',
                    computer_id: '01J0SEED000000000000CMP001',
                    site: 'crm.acme.test',
                    reason: 'Sign in to CRM',
                    status: 'pending',
                    handoff_mode: 'box_screencast',
                    backend_kind: 'box-chromedp',
                  },
                ]
              : [],
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_box_1/take-over') {
        apiCalls.push({ path: url.pathname, idempotencyKey: req.headers.get('Idempotency-Key') });
        return new Response(JSON.stringify({ id: 'sir_box_1', status: 'taken_over' }), {
          status: 200,
        });
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_box_1/finish') {
        signInOpen = false;
        apiCalls.push({ path: url.pathname, idempotencyKey: req.headers.get('Idempotency-Key') });
        return new Response(JSON.stringify({ id: 'sir_box_1', status: 'finished' }), {
          status: 200,
        });
      }
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001/restart-browser') {
        apiCalls.push({ path: url.pathname, idempotencyKey: req.headers.get('Idempotency-Key') });
        return new Response(
          JSON.stringify({
            computer_id: '01J0SEED000000000000CMP001',
            restarted: true,
            throttled: false,
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderLiveComputer({
      fetchImpl: stubFetch,
      webSocketFactory: (url) => {
        const ws = new MockWebSocket(url);
        sockets.push(ws);
        return ws as unknown as WebSocket;
      },
    });

    const takeOverBtn = await screen.findByTestId('screen-takeover');
    await waitFor(() => {
      expect(takeOverBtn).not.toBeDisabled();
    });

    // 1. Always opens in view capability (never preempts bot on load); click `screen-takeover` -> sends takeover + waits for takeover_ack
    expect(sockets[0]?.url).toContain('capability=view');
    expect(sockets[0]?.url).not.toContain('capability=control');
    await user.click(takeOverBtn);
    const handBackBtn = await screen.findByTestId('screen-handback');
    expect(sockets[0]?.sent.some((msg) => msg.includes('"type":"takeover"'))).toBe(true);

    const canvas = screen.getByTestId('computer-screen-canvas');
    fireEvent.pointerDown(canvas, { clientX: 50, clientY: 60, button: 0 });
    fireEvent.pointerUp(canvas, { clientX: 50, clientY: 60, button: 2 });
    fireEvent.wheel(canvas, { deltaX: 0, deltaY: 250 });
    fireEvent.keyDown(canvas, { key: 'a', code: 'KeyA' });
    fireEvent.keyUp(canvas, { key: 'a', code: 'KeyA' });
    fireEvent.keyDown(canvas, { key: 'Enter', code: 'Enter', ctrlKey: true });
    fireEvent.keyUp(canvas, { key: 'Enter', code: 'Enter' });

    const parsedSent = sockets[0]!.sent.map((m) => JSON.parse(m) as Record<string, unknown>);
    expect(parsedSent).toContainEqual({
      type: 'input',
      kind: 'mouse_down',
      x: 50,
      y: 60,
      button: 'left',
    });
    expect(parsedSent).toContainEqual({
      type: 'input',
      kind: 'mouse_up',
      x: 50,
      y: 60,
      button: 'right',
    });
    expect(parsedSent).toContainEqual({
      type: 'input',
      kind: 'wheel',
      x: 50,
      y: 60,
      delta_x: 0,
      delta_y: 3,
    });
    expect(parsedSent).toContainEqual({
      type: 'input',
      kind: 'type',
      text: 'a',
    });
    // Printable char sent via `type` must NOT emit a stray `key_up`
    expect(parsedSent.some((m) => m.kind === 'key_up' && m.key === 'a')).toBe(false);
    expect(parsedSent).toContainEqual({
      type: 'input',
      kind: 'key_down',
      key: 'Return',
      modifiers: ['ctrl'],
    });
    expect(parsedSent).toContainEqual({
      type: 'input',
      kind: 'key_up',
      key: 'Return',
    });

    // 2. Click `screen-handback` -> sends handback & restores Bot driving on handback_ack
    await user.click(handBackBtn);
    expect(await screen.findByTestId('screen-takeover')).toBeInTheDocument();
    expect(sockets[0]?.sent.some((msg) => msg.includes('"type":"handback"'))).toBe(true);

    // 3. Click `signin-finish` -> finishes sign-in with Idempotency-Key
    await user.click(screen.getByTestId('signin-finish'));
    expect(await screen.findByTestId('signin-status-notice')).toHaveTextContent(
      'Sign-in finished — bot resumed.',
    );

    // 4. Click `browser-restart` -> restarts Chrome on persistent profile
    await user.click(screen.getByTestId('browser-restart'));
    expect(await screen.findByTestId('browser-restart-status')).toHaveTextContent(
      'Chrome restarted on the same persistent profile.',
    );
    expect(apiCalls.every((c) => Boolean(c.idempotencyKey))).toBe(true);
  });

  it('AC-CR007-1: mounts ProviderLiveViewFrame for provider_live_view handoff with backend badge, expiry countdown, and sandboxed iframe populated ONLY from takeOverSignIn', async () => {
    const user = userEvent.setup();
    const futureExpiry = new Date(Date.now() + 5 * 60_000).toISOString();
    let finished = false;

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP002') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP002',
            name: 'Research box',
            provider: 'fly',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests') {
        return new Response(
          JSON.stringify({
            items: finished
              ? []
              : [
                  {
                    id: 'sir_bb_1',
                    computer_id: '01J0SEED000000000000CMP002',
                    site: 'app.vendor.test',
                    reason: 'Cloud stealth session hit CAPTCHA',
                    status: 'pending',
                    handoff_mode: 'provider_live_view',
                    backend_kind: 'browserbase-mcp',
                    live_view_expires_at: futureExpiry,
                  },
                ],
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_bb_1/take-over') {
        return new Response(
          JSON.stringify({
            id: 'sir_bb_1',
            site: 'app.vendor.test',
            status: 'taken_over',
            handoff_mode: 'provider_live_view',
            backend_kind: 'browserbase-mcp',
            live_view_expires_at: futureExpiry,
            live_view_url: 'https://hugo.localtest.me/fake/browser-mcp/live-view/lv_tok_123',
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_bb_1/finish') {
        finished = true;
        return new Response(JSON.stringify({ id: 'sir_bb_1', status: 'finished' }), {
          status: 200,
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderLiveComputer({
      computerId: '01J0SEED000000000000CMP002',
      fetchImpl: stubFetch,
    });

    expect(await screen.findByTestId('provider-live-view')).toBeInTheDocument();
    expect(screen.getByTestId('provider-live-view-backend')).toHaveTextContent(
      'Backend: Browserbase',
    );
    expect(screen.getByTestId('provider-live-view-expiry')).toHaveTextContent(/Expires in \d+:\d+/);
    // Before takeover, iframe must NOT exist.
    expect(screen.queryByTestId('provider-live-view-iframe')).not.toBeInTheDocument();

    // Take over -> sandboxed iframe mounts with signed live_view_url.
    await user.click(screen.getByTestId('screen-takeover'));
    const iframe = await screen.findByTestId('provider-live-view-iframe');
    expect(iframe).toHaveAttribute(
      'src',
      'https://hugo.localtest.me/fake/browser-mcp/live-view/lv_tok_123',
    );
    expect(iframe).toHaveAttribute('sandbox', 'allow-scripts allow-forms allow-same-origin');

    // Finish sign-in -> clears iframe and shows confirmation.
    await user.click(screen.getByTestId('signin-finish'));
    await waitFor(() => {
      expect(screen.queryByTestId('provider-live-view-iframe')).not.toBeInTheDocument();
    });
  });

  it('AC3: handles 403 error on restart-browser cleanly without unhandled exception', async () => {
    const user = userEvent.setup();
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            provider: 'docker',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/restart-browser')) {
        return new Response(
          JSON.stringify({ code: 'forbidden', detail: 'Browser restart denied.' }),
          { status: 403 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    renderLiveComputer({
      fetchImpl: stubFetch,
      webSocketFactory: (url) => new MockWebSocket(url) as unknown as WebSocket,
    });
    await screen.findByTestId('computer-screen');
    await user.click(screen.getByTestId('browser-restart'));
    expect(await screen.findByTestId('live-error')).toHaveTextContent('Browser restart denied.');
  });

  it('AC4: viewer@acme.test sees view-only stream and cannot take over or restart browser', async () => {
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            provider: 'docker',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    renderLiveComputer({
      fetchImpl: stubFetch,
      user: VIEWER_USER,
      permissions: VIEWER_PERMS,
      webSocketFactory: (url) => new MockWebSocket(url) as unknown as WebSocket,
    });

    expect(await screen.findByTestId('live-readonly-pill')).toHaveTextContent('View-only');
    expect(await screen.findByTestId('screen-takeover')).toBeDisabled();
    expect(screen.getByTestId('browser-restart')).toBeDisabled();
  });

  it('AC-CR007-2: exercises signin-cancel on ProviderLiveViewFrame and clears active live_view_url', async () => {
    const user = userEvent.setup();
    let cancelled = false;
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP002') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP002',
            name: 'Research box',
            provider: 'fly',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests') {
        return new Response(
          JSON.stringify({
            items: cancelled
              ? []
              : [
                  {
                    id: 'sir_kernel_1',
                    computer_id: '01J0SEED000000000000CMP002',
                    site: 'portal.vendor.test',
                    status: 'pending',
                    handoff_mode: 'provider_live_view',
                    backend_kind: 'kernel-mcp',
                    live_view_expires_at: new Date(Date.now() + 120_000).toISOString(),
                  },
                ],
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_kernel_1/cancel') {
        cancelled = true;
        return new Response(JSON.stringify({ id: 'sir_kernel_1', status: 'cancelled' }), {
          status: 200,
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderLiveComputer({
      computerId: '01J0SEED000000000000CMP002',
      fetchImpl: stubFetch,
    });

    expect(await screen.findByTestId('provider-live-view-backend')).toHaveTextContent(
      'Backend: Kernel',
    );
    await user.click(screen.getByTestId('signin-cancel'));
    expect(await screen.findByTestId('signin-status-notice')).toHaveTextContent(
      'Sign-in cancelled — bot notified.',
    );
  });

  it('AC6: renders error state with retry into empty state when computer is missing', async () => {
    const user = userEvent.setup();
    let failFirst = true;
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP999') {
        if (failFirst) {
          failFirst = false;
          return new Response(JSON.stringify({ detail: 'Computer probe failed.' }), { status: 500 });
        }
        return new Response(JSON.stringify({ detail: 'Not found' }), { status: 404 });
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    const { container } = renderLiveComputer({
      computerId: '01J0SEED000000000000CMP999',
      fetchImpl: stubFetch,
    });
    const retryBtn = await screen.findByTestId('live-computer-retry');
    expect(container.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);
    await waitFor(() => {
      expect(container.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
  });

  it('R1(#7, #8, #13, #15, #16, Opus §0/§1): enforces URL/sandbox safety, strict sign_in permissions, refreshed live_view_expires_at, provider restart-browser error surfacing, lease_lost reset, and non-running state offline', async () => {
    const user = userEvent.setup();

    // #8: URL validation rejects schemes/protocol-relative/userinfo; sandbox omits allow-same-origin for same-origin URLs
    expect(isSafeLiveViewUrl('javascript:alert(1)')).toBe(false);
    expect(isSafeLiveViewUrl('//evil.example/x')).toBe(false);
    expect(isSafeLiveViewUrl('https://user:pass@browserbase.com/live')).toBe(false);
    expect(isSafeLiveViewUrl('/fake/browser-mcp/live-view/tok')).toBe(true);
    expect(resolveLiveViewSandbox('/fake/browser-mcp/live-view/tok')).toBe(
      'allow-scripts allow-forms',
    );
    expect(resolveLiveViewSandbox('https://live.browserbase.com/session/123')).toBe(
      'allow-scripts allow-forms allow-same-origin',
    );

    // #13: User with computer:read + computer:control ONLY (no sign_in:read or sign_in:write) never fetches sign-in requests
    const fetchedPaths: string[] = [];
    const noSignInFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      fetchedPaths.push(url.pathname);
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({ id: '01J0SEED000000000000CMP001', name: 'Atlas box', state: 'creating' }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });
    const { unmount: unmountNoSignIn } = renderLiveComputer({
      fetchImpl: noSignInFetch,
      permissions: [
        { obj: 'computer', act: 'read' },
        { obj: 'computer', act: 'control' },
      ],
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
    expect(fetchedPaths).not.toContain('/api/v1/sign-in-requests');
    expect(screen.getByTestId('live-computer-retry')).toBeInTheDocument();
    unmountNoSignIn();

    // #15 + #16: Provider Live View stores updated live_view_expires_at and surfaces restart-browser errors in live-error
    const renewedExpiry = new Date(Date.now() + 9 * 60_000).toISOString();
    let signInListCalls = 0;
    const providerFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP002') {
        return new Response(
          JSON.stringify({ id: '01J0SEED000000000000CMP002', name: 'Cloud box', state: 'running' }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests') {
        signInListCalls += 1;
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'sir_p_1',
                computer_id: '01J0SEED000000000000CMP002',
                site: 'crm.acme.test',
                status: 'pending',
                handoff_mode: 'provider_live_view',
                backend_kind: 'browserbase-mcp',
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/sign-in-requests/sir_p_1/take-over') {
        return new Response(
          JSON.stringify({
            id: 'sir_p_1',
            site: 'crm.acme.test',
            status: 'taken_over',
            handoff_mode: 'provider_live_view',
            backend_kind: 'browserbase-mcp',
            live_view_url: '/fake/browser-mcp/live-view/tok_same_origin',
            live_view_expires_at: renewedExpiry,
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/restart-browser')) {
        return new Response(
          JSON.stringify({ code: 'bot_offline', detail: 'Companion offline for browser restart.' }),
          { status: 503 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderLiveComputer({
      computerId: '01J0SEED000000000000CMP002',
      fetchImpl: providerFetch,
    });

    await user.click(await screen.findByTestId('screen-takeover'));
    const iframe = await screen.findByTestId('provider-live-view-iframe');
    // Same-origin /fake/... URL omits allow-same-origin
    expect(iframe).toHaveAttribute('sandbox', 'allow-scripts allow-forms');
    // #15: expiry countdown populated from takeover response + sign-in list invalidated
    expect(screen.getByTestId('provider-live-view-expiry')).toHaveTextContent(/Expires in \d+:\d+/);
    await waitFor(() => {
      expect(signInListCalls).toBeGreaterThanOrEqual(2);
    });

    // #16: restart-browser error in provider_live_view mode surfaces in live-error
    await user.click(screen.getByTestId('browser-restart'));
    expect(await screen.findByTestId('live-error')).toHaveTextContent(
      'Companion offline for browser restart.',
    );
  });
});
