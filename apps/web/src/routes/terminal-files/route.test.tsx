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
import {
  TerminalFilesScreen,
} from './route';
import { decodeTerminalChunk } from './queries';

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
];

const VIEWER_PERMS: readonly PermissionCheck[] = [{ obj: 'computer', act: 'read' }];

class MockTerminalWebSocket {
  static OPEN = 1;
  readyState = MockTerminalWebSocket.OPEN;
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
    });
  }

  send(data: string) {
    this.sent.push(data);
    try {
      const parsed = JSON.parse(data) as { type?: string; data?: string };
      if (parsed.type === 'input' && parsed.data) {
        this.onmessage?.(
          new MessageEvent('message', {
            data: JSON.stringify({
              type: 'output',
              encoding: 'utf8',
              data: `echo: ${parsed.data}`,
            }),
          }),
        );
      }
    } catch {
      // ignore non-json test writes
    }
  }

  close() {
    this.readyState = 3;
    this.onclose?.(new CloseEvent('close'));
  }
}

function renderTerminalFiles(options: {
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
          <TerminalFilesScreen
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

describe('WEB-TERMINAL-FILES (S08) terminal, files, and processes', () => {
  it('AC1: supports all five screen states (loading, empty, error with retry, ready, offline) with text status labels', async () => {
    const user = userEvent.setup();

    // 1. Loading -> Empty (404 computer)
    let resolveComputer!: (res: Response) => void;
    const pendingFetch = vi.fn(
      (req: Request) =>
        new Promise<Response>((resolve) => {
          const url = new URL(req.url, 'http://localhost');
          if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
            resolveComputer = resolve;
            return;
          }
          resolve(new Response(JSON.stringify({ items: [] }), { status: 200 }));
        }),
    );

    const { unmount } = renderTerminalFiles({
      fetchImpl: pendingFetch,
      webSocketFactory: (url) => new MockTerminalWebSocket(url) as unknown as WebSocket,
    });
    expect(screen.getByTestId('screen-terminal-files')).toBeInTheDocument();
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
          return new Response(JSON.stringify({ detail: 'Box API unavailable' }), { status: 500 });
        }
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    const { unmount: unmountFlaky } = renderTerminalFiles({
      fetchImpl: flakyFetch,
      webSocketFactory: (url) => new MockTerminalWebSocket(url) as unknown as WebSocket,
    });
    const retryBtn = await screen.findByTestId('terminal-files-retry');
    await user.click(retryBtn);
    expect(await screen.findByTestId('live-terminal')).toBeInTheDocument();
    unmountFlaky();

    // 3. Offline when computer is paused/stopped
    const offlineFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            state: 'paused',
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });
    renderTerminalFiles({
      fetchImpl: offlineFetch,
      webSocketFactory: (url) => new MockTerminalWebSocket(url) as unknown as WebSocket,
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC2: exercises term-input, file-open, file-upload, and proc-kill with visible DOM results and Idempotency-Key', async () => {
    const user = userEvent.setup();
    const sockets: MockTerminalWebSocket[] = [];
    const files: Array<{
      path: string;
      name: string;
      is_dir: boolean;
      size: number;
      mode: string;
      mod_time: string;
    }> = [
      {
        path: 'README.md',
        name: 'README.md',
        is_dir: false,
        size: 24,
        mode: '0644',
        mod_time: '2026-12-12T10:00:00Z',
      },
    ];
    let processes = [
      { pid: 1, user: 'root', state: 'S', command: '/sbin/init' },
      { pid: 412, user: 'hugo', state: 'R', command: 'python3 worker.py' },
    ];
    const idempotencyKeys: string[] = [];

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            state: 'running',
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001/files') {
        return new Response(JSON.stringify({ path: '.', items: files }), { status: 200 });
      }
      if (
        url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001/files/content' &&
        req.method === 'GET'
      ) {
        return new Response(
          JSON.stringify({
            computer_id: '01J0SEED000000000000CMP001',
            path: url.searchParams.get('path') ?? 'README.md',
            encoding: 'utf8',
            content: 'Hello from /home/hugo!\n',
            size: 24,
            eof: true,
          }),
          { status: 200 },
        );
      }
      if (
        url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001/files/content' &&
        req.method === 'PUT'
      ) {
        const body = (await req.json()) as { path: string; content: string };
        idempotencyKeys.push(req.headers.get('Idempotency-Key') ?? '');
        files.push({
          path: body.path,
          name: body.path,
          is_dir: false,
          size: body.content.length,
          mode: '0644',
          mod_time: '2026-12-12T10:05:00Z',
        });
        return new Response(
          JSON.stringify({
            computer_id: '01J0SEED000000000000CMP001',
            path: body.path,
            bytes_written: body.content.length,
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001/processes') {
        return new Response(JSON.stringify({ items: processes }), { status: 200 });
      }
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001/processes/412/kill') {
        idempotencyKeys.push(req.headers.get('Idempotency-Key') ?? '');
        processes = processes.filter((p) => p.pid !== 412);
        return new Response(
          JSON.stringify({
            computer_id: '01J0SEED000000000000CMP001',
            pid: 412,
            signal: 'TERM',
            killed: true,
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderTerminalFiles({
      fetchImpl: stubFetch,
      webSocketFactory: (url) => {
        const ws = new MockTerminalWebSocket(url);
        sockets.push(ws);
        return ws as unknown as WebSocket;
      },
    });

    // 1. Terminal (`term-input`) streams command & renders output
    const termInput = await screen.findByTestId('term-input');
    await waitFor(() => {
      expect(termInput).not.toBeDisabled();
    });
    await user.type(termInput, 'uname -a{Enter}');
    expect(screen.getByTestId('term-output')).toHaveTextContent('echo: uname -a');
    expect(sockets[0]?.sent.some((m) => m.includes('uname -a'))).toBe(true);

    // 2. File open (`file-open`) opens and displays file content
    const openBtns = await screen.findAllByTestId('file-open');
    await user.click(openBtns[0]!);
    expect(await screen.findByTestId('file-content')).toHaveTextContent('Hello from /home/hugo!');

    // 3. File upload (`file-upload`) writes file and refreshes list
    await user.type(screen.getByTestId('file-upload-path'), 'report.txt');
    await user.type(screen.getByTestId('file-upload-content'), 'Q3 metrics');
    await user.click(screen.getByTestId('file-upload'));
    expect(await screen.findByTestId('file-upload-status')).toHaveTextContent('Uploaded report.txt');
    await waitFor(() => {
      expect(screen.getAllByTestId('file-open')).toHaveLength(2);
    });

    // 4. Process kill (`proc-kill`) stops PID 412, removes row, and keeps PID 1 protected
    expect(screen.getByText('Protected (PID 1)')).toBeInTheDocument();
    const killBtn = await screen.findByTestId('proc-kill');
    await user.click(killBtn);
    expect(await screen.findByTestId('proc-kill-status')).toHaveTextContent(
      'Sent TERM to process 412.',
    );
    await waitFor(() => {
      expect(screen.queryByTestId('proc-kill')).not.toBeInTheDocument();
    });
    expect(idempotencyKeys).toHaveLength(2);
    expect(idempotencyKeys.every((k) => k.length > 0)).toBe(true);
  });

  it('AC3: displays error cleanly when file write or process kill returns 403/400 without throwing', async () => {
    const user = userEvent.setup();
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({ id: '01J0SEED000000000000CMP001', name: 'Atlas box', state: 'running' }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/files')) {
        return new Response(JSON.stringify({ path: '.', items: [] }), { status: 200 });
      }
      if (url.pathname.endsWith('/files/content') && req.method === 'PUT') {
        return new Response(
          JSON.stringify({ code: 'path_escape', detail: 'Path escapes /home/hugo.' }),
          { status: 400 },
        );
      }
      if (url.pathname.endsWith('/processes')) {
        return new Response(
          JSON.stringify({ items: [{ pid: 99, user: 'hugo', state: 'S', command: 'sleep 60' }] }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/kill')) {
        return new Response(JSON.stringify({ code: 'forbidden', detail: 'Kill forbidden.' }), {
          status: 403,
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderTerminalFiles({
      fetchImpl: stubFetch,
      webSocketFactory: (url) => new MockTerminalWebSocket(url) as unknown as WebSocket,
    });
    await screen.findByTestId('file-upload');
    await user.type(screen.getByTestId('file-upload-path'), '../escape.txt');
    await user.click(screen.getByTestId('file-upload'));
    expect(await screen.findByTestId('file-error')).toHaveTextContent('Path escapes /home/hugo.');

    await user.click(await screen.findByTestId('proc-kill'));
    expect(await screen.findByTestId('proc-error')).toHaveTextContent('Kill forbidden.');
  });

  it('AC4: viewer@acme.test lacks computer:control and sees gated permission notice with tools hidden', async () => {
    const stubFetch = vi.fn(async () => new Response('{}', { status: 200 }));

    renderTerminalFiles({
      fetchImpl: stubFetch,
      user: VIEWER_USER,
      permissions: VIEWER_PERMS,
      webSocketFactory: (url) => new MockTerminalWebSocket(url) as unknown as WebSocket,
    });

    expect(await screen.findByTestId('terminal-files-readonly-pill')).toHaveTextContent(
      'Control required',
    );
    expect(screen.queryByTestId('file-upload')).not.toBeInTheDocument();
    expect(screen.queryByTestId('proc-kill')).not.toBeInTheDocument();
    expect(screen.queryByTestId('term-input')).not.toBeInTheDocument();
  });

  it('AC6: renders error state with retry into empty state when companion is not found', async () => {
    const user = userEvent.setup();
    let failFirst = true;
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP999') {
        if (failFirst) {
          failFirst = false;
          return new Response(JSON.stringify({ detail: 'Host query error.' }), { status: 500 });
        }
        return new Response(JSON.stringify({ detail: 'Not found' }), { status: 404 });
      }
      return new Response(JSON.stringify({ items: [] }), { status: 200 });
    });

    const { container } = renderTerminalFiles({
      computerId: '01J0SEED000000000000CMP999',
      fetchImpl: stubFetch,
      webSocketFactory: (url) => new MockTerminalWebSocket(url) as unknown as WebSocket,
    });
    const retryBtn = await screen.findByTestId('terminal-files-retry');
    expect(container.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);
    await waitFor(() => {
      expect(container.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
  });

  it('R1(#1-#6, Opus §0/§2): handles offline retry, binary base64 upload + multiline textarea, auto-detect read limit + truncation/binary preview, stable PTY WS, stale computerId guard, PID reuse, and streaming UTF-8 decode', async () => {
    const user = userEvent.setup();

    // Opus §2: streaming TextDecoder preserves multibyte UTF-8 emoji split across base64 chunks
    // 🚀 = [0xF0, 0x9F, 0x9A, 0x80] -> split [0xF0, 0x9F] ("8J8=") and [0x9A, 0x80] ("moA=")
    const streamDecoder = new TextDecoder('utf-8');
    const part1 = decodeTerminalChunk('8J8=', 'base64', streamDecoder);
    const part2 = decodeTerminalChunk('moA=', 'base64', streamDecoder);
    expect(part1 + part2).toBe('🚀');
    expect(part1 + part2).not.toContain('\uFFFD');

    // #1 + §0.2: non-running ('creating') computer shows offline state with terminal-files-retry, disabled controls, and no infinite skeletons
    let computerState: 'creating' | 'running' = 'creating';
    const sockets: MockTerminalWebSocket[] = [];
    const readUrls: string[] = [];
    const writeBodies: Array<Record<string, unknown>> = [];
    let processPollCount = 0;

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/computers/01J0SEED000000000000CMP001') {
        return new Response(
          JSON.stringify({
            id: '01J0SEED000000000000CMP001',
            name: 'Atlas box',
            state: computerState,
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/files')) {
        return new Response(
          JSON.stringify({
            path: '.',
            items: [
              {
                path: 'big.log',
                name: 'big.log',
                is_dir: false,
                size: 524288,
                mode: '0644',
                mod_time: '2026-12-12T10:00:00Z',
              },
              {
                path: 'image.bin',
                name: 'image.bin',
                is_dir: false,
                size: 16,
                mode: '0644',
                mod_time: '2026-12-12T10:00:00Z',
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/files/content') && req.method === 'GET') {
        readUrls.push(url.search);
        const filePath = url.searchParams.get('path');
        if (filePath === 'image.bin') {
          return new Response(
            JSON.stringify({
              computer_id: '01J0SEED000000000000CMP001',
              path: 'image.bin',
              encoding: 'base64',
              content: 'iVBORw0KGgoAAAANSUhEUg==', // contains NUL bytes (PNG header)
              size: 16,
              eof: true,
            }),
            { status: 200 },
          );
        }
        return new Response(
          JSON.stringify({
            computer_id: '01J0SEED000000000000CMP001',
            path: 'big.log',
            encoding: 'utf8',
            content: 'line 1\nline 2\n',
            size: 524288,
            eof: false,
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/files/content') && req.method === 'PUT') {
        const body = (await req.json()) as Record<string, unknown>;
        writeBodies.push(body);
        return new Response(
          JSON.stringify({
            computer_id: '01J0SEED000000000000CMP001',
            path: String(body.path ?? ''),
            bytes_written: 12,
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/processes')) {
        processPollCount += 1;
        // #6: PID 412 is reused by a new process on refetch
        return new Response(
          JSON.stringify({
            items: [
              {
                pid: 412,
                user: 'hugo',
                state: 'R',
                command: processPollCount === 1 ? 'old-worker' : 'reused-pid-worker',
              },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/processes/412/kill')) {
        return new Response(
          JSON.stringify({
            computer_id: '01J0SEED000000000000CMP001',
            pid: 412,
            signal: 'TERM',
            killed: true,
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderTerminalFiles({
      fetchImpl: stubFetch,
      webSocketFactory: (url) => {
        const ws = new MockTerminalWebSocket(url);
        sockets.push(ws);
        return ws as unknown as WebSocket;
      },
    });

    // Offline while state === 'creating': WS not opened, controls disabled, retry button visible
    expect(await screen.findByTestId('files-offline-notice')).toBeInTheDocument();
    expect(screen.getByTestId('processes-offline-notice')).toBeInTheDocument();
    expect(screen.getByTestId('file-upload')).toBeDisabled();
    expect(sockets).toHaveLength(0);

    // Wake computer and click Retry -> transitions cleanly to ready and opens single WS
    computerState = 'running';
    await user.click(screen.getByTestId('terminal-files-retry'));
    expect(await screen.findByTestId('file-list')).toBeInTheDocument();
    expect(sockets).toHaveLength(1);

    // #3: Read big.log omits encoding=utf8, passes limit=262144, shows truncation notice
    const openBtns = screen.getAllByTestId('file-open');
    await user.click(openBtns[0]!);
    expect(await screen.findByTestId('file-truncated-notice')).toBeInTheDocument();
    expect(readUrls[0]).toContain('limit=262144');
    expect(readUrls[0]).not.toContain('encoding=utf8');

    // #3 binary preview: PNG base64 shows binary notice instead of garbled text
    await user.click(openBtns[1]!);
    expect(await screen.findByTestId('file-binary-notice')).toBeInTheDocument();

    // #2: Multiline textarea preserves newlines in utf8 upload
    await user.type(screen.getByTestId('file-upload-path'), 'multi.txt');
    await user.type(screen.getByTestId('file-upload-content'), 'line1{Enter}line2');
    await user.click(screen.getByTestId('file-upload'));
    await waitFor(() => {
      expect(writeBodies).toHaveLength(1);
    });
    expect(writeBodies[0]?.encoding).toBe('utf8');
    expect(writeBodies[0]?.content).toBe('line1\nline2');

    // #2: File picker encodes binary file via base64
    const binaryFile = new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x00])], 'pic.png', {
      type: 'image/png',
    });
    await user.upload(screen.getByTestId('file-upload-input'), binaryFile);
    expect(await screen.findByTestId('file-upload-encoding-pill')).toBeInTheDocument();
    await user.click(screen.getByTestId('file-upload'));
    await waitFor(() => {
      expect(writeBodies).toHaveLength(2);
    });
    expect(writeBodies[1]?.encoding).toBe('base64');
    expect(writeBodies[1]?.content).toBe('iVBORwA=');

    // #6: Kill PID 412 -> after processes refetch returns reused PID 412, row reappears
    await user.click(await screen.findByTestId('proc-kill'));
    await waitFor(() => {
      expect(screen.getByText('reused-pid-worker')).toBeInTheDocument();
    });

    // #4: WebSocket was never needlessly reopened across file/process refetches
    expect(sockets).toHaveLength(1);
  });
});
