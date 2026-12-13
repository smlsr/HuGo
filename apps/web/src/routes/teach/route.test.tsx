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
import { TeachScreen } from './route';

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
  { obj: 'teach', act: 'read' },
  { obj: 'teach', act: 'write' },
  { obj: 'skill', act: 'read' },
  { obj: 'skill', act: 'write' },
  { obj: 'bot', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'teach', act: 'read' },
  { obj: 'bot', act: 'read' },
];

function renderTeach(options: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly PermissionCheck[];
  user?: AuthUser;
  botId?: string;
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
          <TeachScreen botId={options.botId ?? '01J0SEED0000000000000B0T01'} />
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

describe('WEB-TEACH (S09) teach a task recording, protected input, draft review, save, and test', () => {
  it('AC1: supports all five screen states (loading, empty, error with retry, ready, offline) with text status labels', async () => {
    const user = userEvent.setup();

    // 1. Loading -> Empty (404 bot)
    let resolveBot!: (res: Response) => void;
    const pendingFetch = vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          resolveBot = resolve;
        }),
    );
    const { unmount } = renderTeach({ fetchImpl: pendingFetch });
    expect(screen.getByTestId('screen-teach')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();

    await act(async () => {
      resolveBot(new Response('{}', { status: 404 }));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    unmount();

    // 2. Error -> Retry -> Ready
    let attempts = 0;
    const flakyFetch = vi.fn(async () => {
      attempts += 1;
      if (attempts === 1) {
        return new Response(JSON.stringify({ detail: 'Bot lookup error' }), { status: 500 });
      }
      return new Response(
        JSON.stringify({ id: '01J0SEED0000000000000B0T01', name: 'atlas' }),
        { status: 200 },
      );
    });
    const { unmount: unmountFlaky } = renderTeach({ fetchImpl: flakyFetch });
    const retryBtn = await screen.findByTestId('teach-retry');
    await user.click(retryBtn);
    expect(await screen.findByTestId('teach-start')).toBeInTheDocument();
    expect(screen.getByText('Idle')).toBeInTheDocument();
    unmountFlaky();

    // 3. Offline
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    const offlineFetch = vi.fn(async () =>
      new Response(JSON.stringify({ code: 'bot_offline', detail: 'Bot offline' }), { status: 503 }),
    );
    renderTeach({ fetchImpl: offlineFetch });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC2: exercises teach-start, teach-protected-input (suppresses secret capture), teach-stop, draft-save, and draft-test with Idempotency-Key', async () => {
    const user = userEvent.setup();
    const stopPayloads: unknown[] = [];
    const idempotencyKeys: string[] = [];

    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/01J0SEED0000000000000B0T01') {
        return new Response(
          JSON.stringify({ id: '01J0SEED0000000000000B0T01', name: 'atlas' }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/bots/01J0SEED0000000000000B0T01/teach/sessions') {
        idempotencyKeys.push(req.headers.get('Idempotency-Key') ?? '');
        return new Response(
          JSON.stringify({
            id: '01J0TEACH00000000000000001',
            bot_id: '01J0SEED0000000000000B0T01',
            goal: 'Export weekly leads CSV',
            status: 'recording',
            max_duration_seconds: 600,
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/teach/sessions/01J0TEACH00000000000000001/stop') {
        idempotencyKeys.push(req.headers.get('Idempotency-Key') ?? '');
        stopPayloads.push(await req.json());
        return new Response(
          JSON.stringify({
            id: '01J0TEACH00000000000000001',
            bot_id: '01J0SEED0000000000000B0T01',
            goal: 'Export weekly leads CSV',
            status: 'drafted',
            draft: {
              name: 'export-weekly-leads',
              description: 'Exports weekly leads CSV from CRM',
              steps_count: 4,
              skill_md: '---\nname: export-weekly-leads\n---\n# When to use\nWeekly CRM export.',
              replay_yaml: 'steps:\n  - do: click\n    find: [{ role: button, name: Export }]',
            },
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/teach/sessions/01J0TEACH00000000000000001/save') {
        idempotencyKeys.push(req.headers.get('Idempotency-Key') ?? '');
        return new Response(
          JSON.stringify({
            id: '01J0TEACH00000000000000001',
            bot_id: '01J0SEED0000000000000B0T01',
            status: 'saved',
            skill_id: '01J0SKILL00000000000000099',
          }),
          { status: 200 },
        );
      }
      if (url.pathname === '/api/v1/skills/01J0SKILL00000000000000099/test') {
        idempotencyKeys.push(req.headers.get('Idempotency-Key') ?? '');
        return new Response(
          JSON.stringify({
            id: '01J0SKILL00000000000000099',
            ok: true,
            valid: true,
            mode: 'validate',
            output: 'All 7 SKILL.md sections and replay.yaml verified.',
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderTeach({ fetchImpl: stubFetch });

    // 1. `teach-start` starts recording and displays recording chrome + 10:00 timer
    const startBtn = await screen.findByTestId('teach-start');
    await user.click(startBtn);
    expect(await screen.findByTestId('teach-recording-chrome')).toBeInTheDocument();
    expect(screen.getByTestId('teach-timer')).toHaveTextContent('00:00 / 10:00');

    // Add one non-secret narration note while capture is active
    await user.type(screen.getByTestId('teach-note-input'), 'Click Export button');
    await user.click(screen.getByTestId('teach-note-add'));
    expect(screen.getByTestId('teach-recorded-notes')).toHaveTextContent('Click Export button');

    // 2. `teach-protected-input` toggles protected mode -> typed secret is NEVER recorded
    const protectedBtn = screen.getByTestId('teach-protected-input');
    await user.click(protectedBtn);
    expect(protectedBtn).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('teach-protected-status')).toHaveTextContent(
      'Protected input active',
    );
    const secretField = screen.getByTestId('teach-protected-field');
    expect(secretField).toHaveAttribute('type', 'password');
    await user.type(secretField, 'super-secret-password-999');

    // 3. `teach-stop` stops recording and displays DraftSkillCard without leaked secret
    await user.click(screen.getByTestId('teach-stop'));
    expect(await screen.findByTestId('draft-skill-card')).toBeInTheDocument();
    expect(screen.getByTestId('draft-name-input')).toHaveValue('export-weekly-leads');
    expect(JSON.stringify(stopPayloads)).not.toContain('super-secret-password-999');
    expect(JSON.stringify(stopPayloads)).toContain('Click Export button');

    // 4. `draft-save` saves draft as skill
    await user.click(screen.getByTestId('draft-save'));
    expect(await screen.findByTestId('draft-save-status')).toHaveTextContent(
      'Skill "export-weekly-leads" saved.',
    );

    // 5. `draft-test` runs skill test and displays visible test result
    await user.click(screen.getByTestId('draft-test'));
    expect(await screen.findByTestId('draft-test-status')).toHaveTextContent(
      'Test run started — skill passed validation.',
    );
    expect(screen.getByTestId('draft-test-status')).toHaveTextContent(
      'All 7 SKILL.md sections and replay.yaml verified.',
    );

    expect(idempotencyKeys).toHaveLength(4);
    expect(idempotencyKeys.every((k) => k.length > 0)).toBe(true);
  });

  it('AC3: handles 503 bot_offline and 403 forbidden on teach-start cleanly without unhandled exceptions', async () => {
    const user = userEvent.setup();
    let mode: 'offline' | 'forbidden' = 'offline';
    const stubFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/01J0SEED0000000000000B0T01') {
        return new Response(
          JSON.stringify({ id: '01J0SEED0000000000000B0T01', name: 'atlas' }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/teach/sessions')) {
        if (mode === 'offline') {
          return new Response(
            JSON.stringify({ code: 'bot_offline', detail: 'Bot atlas is offline.' }),
            { status: 503 },
          );
        }
        return new Response(
          JSON.stringify({ code: 'forbidden', detail: 'Teach write permission denied.' }),
          { status: 403 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    renderTeach({ fetchImpl: stubFetch });
    const startBtn = await screen.findByTestId('teach-start');
    await user.click(startBtn);
    expect(await screen.findByTestId('teach-offline-banner')).toHaveTextContent(
      'Bot atlas is offline.',
    );

    mode = 'forbidden';
    await user.click(startBtn);
    expect(await screen.findByTestId('teach-error')).toHaveTextContent(
      'Teach write permission denied.',
    );
  });

  it('AC4: viewer@acme.test lacks teach:write and sees view-only badge with teach-start disabled', async () => {
    const stubFetch = vi.fn(async () =>
      new Response(
        JSON.stringify({ id: '01J0SEED0000000000000B0T01', name: 'atlas' }),
        { status: 200 },
      ),
    );

    renderTeach({
      fetchImpl: stubFetch,
      user: VIEWER_USER,
      permissions: VIEWER_PERMS,
    });

    expect(await screen.findByTestId('teach-readonly-pill')).toHaveTextContent('View-only');
    expect(await screen.findByTestId('teach-start')).toBeDisabled();
  });

  it('AC6: renders error state with retry into empty state when bot does not exist', async () => {
    const user = userEvent.setup();
    let failFirst = true;
    const stubFetch = vi.fn(async () => {
      if (failFirst) {
        failFirst = false;
        return new Response(JSON.stringify({ detail: 'Bot lookup failed.' }), { status: 500 });
      }
      return new Response(JSON.stringify({ detail: 'Not found' }), { status: 404 });
    });

    const { container } = renderTeach({
      botId: '01J0SEED0000000000000B0T99',
      fetchImpl: stubFetch,
    });
    const retryBtn = await screen.findByTestId('teach-retry');
    expect(container.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);
    await waitFor(() => {
      expect(container.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
  });

  it('R1(#18, #19, #21, #22, #23, #24): enforces draft-test permissions, preserves protectedInput on stop failure, exposes offline teach-retry, validates cleared draft name, fetches missing draft on resume, and gates narration notes', async () => {
    const user = userEvent.setup();

    // #21: Offline state renders teach-retry and refetches bot
    let offlineAttempt = 0;
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    const offlineRecoverFetch = vi.fn(async () => {
      offlineAttempt += 1;
      if (offlineAttempt === 1) {
        return new Response(JSON.stringify({ code: 'bot_offline', detail: 'Bot offline' }), {
          status: 503,
        });
      }
      return new Response(
        JSON.stringify({ id: '01J0SEED0000000000000B0T01', name: 'atlas' }),
        { status: 200 },
      );
    });
    const { unmount: unmountOffline } = renderTeach({ fetchImpl: offlineRecoverFetch });
    const offlineRetry = await screen.findByTestId('teach-retry');
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
    await user.click(offlineRetry);
    expect(await screen.findByTestId('teach-start')).toBeInTheDocument();
    unmountOffline();

    // #19: Failed stop keeps protectedInput active
    const failStopFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/01J0SEED0000000000000B0T01') {
        return new Response(JSON.stringify({ id: '01J0SEED0000000000000B0T01', name: 'atlas' }), {
          status: 200,
        });
      }
      if (url.pathname.endsWith('/teach/sessions')) {
        return new Response(
          JSON.stringify({
            id: '01J0TEACH00000000000000002',
            bot_id: '01J0SEED0000000000000B0T01',
            status: 'recording',
            goal: 'Login flow',
          }),
          { status: 200 },
        );
      }
      if (url.pathname.endsWith('/stop')) {
        return new Response(JSON.stringify({ detail: 'Transient compile error' }), { status: 500 });
      }
      return new Response('{}', { status: 404 });
    });
    const { unmount: unmountStopFail } = renderTeach({ fetchImpl: failStopFetch });
    await user.click(await screen.findByTestId('teach-start'));
    const protBtn = await screen.findByTestId('teach-protected-input');
    await user.click(protBtn);
    expect(protBtn).toHaveAttribute('aria-pressed', 'true');
    await user.click(screen.getByTestId('teach-stop'));
    expect(await screen.findByTestId('teach-error')).toHaveTextContent('Transient compile error');
    expect(screen.getByTestId('teach-protected-input')).toHaveAttribute('aria-pressed', 'true');
    unmountStopFail();

    // #18 + #22 + #23: Resumed drafted session without inline draft fetches GET /draft,
    // clearing draft-name fails validation, and draft-test requires skill:write + teach:write when unsaved
    const draftFetch = vi.fn(async (req: Request) => {
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/01J0SEED0000000000000B0T01') {
        return new Response(JSON.stringify({ id: '01J0SEED0000000000000B0T01', name: 'atlas' }), {
          status: 200,
        });
      }
      if (url.pathname === '/api/v1/teach/sessions/01J0TEACH00000000000000003/draft') {
        return new Response(
          JSON.stringify({
            id: '01J0TEACH00000000000000003',
            bot_id: '01J0SEED0000000000000B0T01',
            status: 'drafted',
            draft: {
              name: 'resumed-skill',
              description: 'Resumed from server',
              skill_md: '# Skill',
              replay_yaml: 'steps: []',
            },
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 404 });
    });

    const bundle = createHugoApiClient({ fetch: draftFetch, allowCookieRefresh: false });
    const authTeachOnly = createAuthController({
      apiClient: bundle.client,
      tokenStore: createMemoryTokenStore(),
      initialState: {
        status: 'authenticated',
        user: OWNER_USER,
        // Has teach:write ONLY (no skill:write) -> draft-test MUST be disabled!
        permissions: new Set(['teach:read', 'teach:write', 'bot:read']),
        permissionsLoaded: true,
      },
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const { unmount: unmountDraft } = render(
      <QueryClientProvider client={qc}>
        <ApiClientProvider bundle={bundle}>
          <AuthProvider controller={authTeachOnly} autoLoad={false}>
            <TeachScreen
              botId="01J0SEED0000000000000B0T01"
              initialSession={{
                id: '01J0TEACH00000000000000003',
                bot_id: '01J0SEED0000000000000B0T01',
                status: 'drafted',
              }}
            />
          </AuthProvider>
        </ApiClientProvider>
      </QueryClientProvider>,
    );

    // #23: Draft fetched and hydrated automatically
    const nameInput = await screen.findByTestId('draft-name-input');
    await waitFor(() => {
      expect(nameInput).toHaveValue('resumed-skill');
    });
    // #18: Without skill:write, draft-test is disabled
    expect(screen.getByTestId('draft-test')).toBeDisabled();

    // #22: Clearing draft name triggers validation error instead of falling back
    await user.clear(nameInput);
    await user.click(screen.getByTestId('draft-save'));
    expect(await screen.findByTestId('teach-error')).toHaveTextContent(
      'Provide a skill name before saving.',
    );
    unmountDraft();

    // #24: Viewer lacking teach:write has teach-note-input and teach-note-add disabled when recording
    const viewerRecBundle = createHugoApiClient({ fetch: failStopFetch, allowCookieRefresh: false });
    const authViewer = createAuthController({
      apiClient: viewerRecBundle.client,
      tokenStore: createMemoryTokenStore(),
      initialState: {
        status: 'authenticated',
        user: VIEWER_USER,
        permissions: new Set(['teach:read', 'bot:read']),
        permissionsLoaded: true,
      },
    });
    const qcViewer = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={qcViewer}>
        <ApiClientProvider bundle={viewerRecBundle}>
          <AuthProvider controller={authViewer} autoLoad={false}>
            <TeachScreen
              botId="01J0SEED0000000000000B0T01"
              initialSession={{
                id: '01J0TEACH00000000000000004',
                bot_id: '01J0SEED0000000000000B0T01',
                status: 'recording',
                goal: 'Viewer check',
              }}
            />
          </AuthProvider>
        </ApiClientProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByTestId('teach-note-input')).toBeDisabled();
    expect(screen.getByTestId('teach-note-add')).toBeDisabled();
  });
});
