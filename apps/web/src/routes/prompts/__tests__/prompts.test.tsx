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
  type PermissionCheck,
} from '../../../app';
import {
  ACCOUNT_ACME_ID,
  BOT_ATLAS_ID,
  BOT_SCOUT_ID,
  RUN_PRIMARY_ID,
  USER_OWNER_ID,
} from '../../../test/collabIds';
import { PromptPackInspector, PromptStudioScreen } from '../index';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderWithProviders(
  ui: React.ReactNode,
  opts: {
    fetchImpl: typeof fetch;
    permissions: readonly PermissionCheck[];
    permissionsLoaded?: boolean;
  },
) {
  const bundle = createHugoApiClient({ fetch: opts.fetchImpl });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: {
        id: USER_OWNER_ID,
        email: 'owner@acme.test',
        name: 'Owner',
        accountId: ACCOUNT_ACME_ID,
      },
      permissions: new Set(opts.permissions.map((p) => `${p.obj}:${p.act}`)),
      permissionsLoaded: opts.permissionsLoaded ?? true,
    },
  });
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={auth}>{ui}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

const SLOTS = [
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

const BOTS_LIST = [
  { id: BOT_ATLAS_ID, name: 'Atlas', handle: 'atlas', address: '@atlas' },
  { id: BOT_SCOUT_ID, name: 'Scout', handle: 'scout', address: '@scout' },
];

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CAP-COLLAB-UI-01 Prompt Studio & Prompt Pack Inspector (S46)', () => {
  it('AC1: Given a viewer without prompt:write, when S46 loads, then override edit/activate/revert buttons are hidden', async () => {
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: BOTS_LIST });
      if (url.pathname === '/api/v1/prompt-slots') {
        return jsonResponse({ items: SLOTS });
      }
      if (url.pathname.endsWith('/effective')) {
        return jsonResponse({
          slot_id: 'sys.role',
          placement: 'system_stable',
          locked: false,
          layers: [],
          template: 'You are {{.BotName}}.',
          checksum: 'abc1234567890',
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides') {
        return jsonResponse({
          items: [
            {
              id: 'pov_1',
              scope_kind: 'account',
              slot_id: 'sys.role',
              mode: 'replace',
              status: 'active',
              version: 1,
              template: 'Custom',
            },
          ],
        });
      }
      if (url.pathname.endsWith('/revisions')) {
        return jsonResponse({
          items: [{ id: 'rev_1', override_id: 'pov_1', version: 1, mode: 'replace', status: 'active' }],
        });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [{ obj: 'prompt', act: 'read' }],
    });

    expect(await screen.findByTestId('screen-prompts')).toBeInTheDocument();
    expect(await screen.findAllByTestId('prompt-slot-row')).toHaveLength(2);
    expect(screen.queryByTestId('prompt-override-new')).not.toBeInTheDocument();
    expect(screen.queryByTestId('prompt-override-activate')).not.toBeInTheDocument();
    expect(screen.queryByTestId('prompt-override-revert')).not.toBeInTheDocument();
    expect(screen.queryByTestId('prompt-override-archive')).not.toBeInTheDocument();
    expect(screen.queryByTestId('prompt-platform-edit')).not.toBeInTheDocument();
  });

  it('AC2 (C4, C6, C8, X6): Draft validation error, PATCH draft vs POST new, activate closes editor, variable insertion (fence & leading dot), bot select preview, revert, archive, platform edit', async () => {
    const user = userEvent.setup();
    let created = false;
    let activated = false;
    let patchCount = 0;
    let postCount = 0;
    const overrideQueries: string[] = [];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots' && input.method === 'GET') {
        return jsonResponse({ items: BOTS_LIST });
      }
      if (url.pathname === '/api/v1/prompt-slots' && input.method === 'GET') {
        return jsonResponse({ items: SLOTS });
      }
      if (url.pathname.endsWith('/effective')) {
        return jsonResponse({
          slot_id: 'sys.role',
          placement: 'system_stable',
          locked: false,
          layers: activated
            ? [{ level: 'bot', override_id: 'pov_2', version: 2, mode: 'replace', checksum: 'def999' }]
            : [],
          template: activated ? 'You are {{.BotName}} (strict).' : 'You are {{.BotName}}.',
          checksum: activated ? 'def999000111' : 'abc123000111',
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides' && input.method === 'GET') {
        overrideQueries.push(url.search);
        return jsonResponse({
          items: created
            ? [
                {
                  id: 'pov_2',
                  scope_kind: 'bot',
                  scope_id: BOT_ATLAS_ID,
                  slot_id: 'sys.role',
                  mode: 'replace',
                  status: activated ? 'active' : 'draft',
                  version: activated ? 2 : 1,
                  template: 'You are {{.BotName}} (strict).',
                },
              ]
            : [],
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides' && input.method === 'POST') {
        postCount += 1;
        const body = (await input.json()) as { template: string };
        if (body.template.includes('UnknownVar')) {
          return jsonResponse(
            {
              title: 'Template validation failed',
              detail: 'Unknown variable UnknownVar',
              line: 1,
              column: 12,
              status: 422,
            },
            422,
          );
        }
        created = true;
        return jsonResponse(
          {
            id: 'pov_2',
            scope_kind: 'bot',
            scope_id: BOT_ATLAS_ID,
            slot_id: 'sys.role',
            mode: 'replace',
            status: 'draft',
            version: 1,
            template: body.template,
          },
          201,
        );
      }
      if (url.pathname === '/api/v1/prompt-overrides/pov_2' && input.method === 'PATCH') {
        patchCount += 1;
        const body = (await input.json()) as { template: string };
        return jsonResponse({
          id: 'pov_2',
          scope_kind: 'bot',
          scope_id: BOT_ATLAS_ID,
          slot_id: 'sys.role',
          mode: 'replace',
          status: 'draft',
          version: 2,
          template: body.template,
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides/pov_2/activate' && input.method === 'POST') {
        activated = true;
        return jsonResponse({
          id: 'pov_2',
          scope_kind: 'bot',
          scope_id: BOT_ATLAS_ID,
          slot_id: 'sys.role',
          mode: 'replace',
          status: 'active',
          version: 2,
          template: 'You are {{.BotName}} (strict).',
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides/pov_2/revisions') {
        return jsonResponse({
          items: [
            { id: 'rev_1', override_id: 'pov_2', version: 1, mode: 'replace', status: 'draft' },
            ...(activated
              ? [{ id: 'rev_2', override_id: 'pov_2', version: 2, mode: 'replace', status: 'active' }]
              : []),
          ],
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides/pov_2/revert' && input.method === 'POST') {
        return jsonResponse({
          id: 'pov_2',
          scope_kind: 'bot',
          scope_id: BOT_ATLAS_ID,
          slot_id: 'sys.role',
          mode: 'replace',
          status: 'active',
          version: 3,
          template: 'You are {{.BotName}}.',
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides/pov_2' && input.method === 'DELETE') {
        created = false;
        return new Response(null, { status: 204 });
      }
      if (url.pathname === '/api/v1/prompt-preview' && input.method === 'POST') {
        return jsonResponse({
          pack_sha: 'sha256_preview_1234567890',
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
        });
      }
      if (url.pathname === '/api/v1/platform/prompt-overrides' && input.method === 'GET') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname.startsWith('/api/v1/platform/prompt-overrides/') && input.method === 'PUT') {
        return jsonResponse({
          id: 'plat_1',
          scope_kind: 'platform',
          slot_id: 'sys.role',
          mode: 'replace',
          status: 'active',
          version: 1,
          template: 'Platform default',
        });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(
      <PromptStudioScreen initialBotId={BOT_ATLAS_ID} initialScope="bot" />,
      {
        fetchImpl: fetchMock as unknown as typeof fetch,
        permissions: [
          { obj: 'bot', act: 'read' },
          { obj: 'prompt', act: 'read' },
          { obj: 'prompt', act: 'write' },
          { obj: 'prompt', act: 'admin' },
          { obj: 'platform', act: 'admin' },
        ],
      },
    );

    const rows = await screen.findAllByTestId('prompt-slot-row');
    await user.click(rows.find((r) => r.getAttribute('data-slot-id') === 'sys.role')!);

    // C6: Switching to account clears scopeId and omits scope_id from list query
    await user.selectOptions(screen.getByTestId('prompt-scope-select'), 'account');
    await waitFor(() => {
      expect(overrideQueries.some((q) => q.includes('scope_kind=account') && !q.includes('scope_id='))).toBe(true);
    });
    await user.selectOptions(screen.getByTestId('prompt-scope-select'), 'bot');
    const scopeIdInput = screen.getByTestId('prompt-scope-id-input');
    await user.clear(scopeIdInput);
    await user.type(scopeIdInput, BOT_ATLAS_ID);

    // Open draft editor — C4: Activate/Archive buttons not rendered before draft exists
    await user.click(screen.getByTestId('prompt-override-new'));
    expect(screen.queryByTestId('prompt-override-activate')).not.toBeInTheDocument();

    // C8: Trusted var with leading dot avoids double-dot; untrusted var inserts fence helper
    const templateInput = screen.getByTestId('prompt-override-template') as HTMLTextAreaElement;
    await user.clear(templateInput);
    await user.click(screen.getByRole('button', { name: /\.Clock\.Weekday/ }));
    await user.click(screen.getByRole('button', { name: /ExternalNote/ }));
    expect(templateInput.value).toContain('{{ .Clock.Weekday }}');
    expect(templateInput.value).not.toContain('{{ ..Clock.Weekday }}');
    expect(templateInput.value).toContain('{{ fence .ExternalNote "ExternalNote" }}');

    // Trigger 422 validation error with line/column
    await user.clear(templateInput);
    await user.type(templateInput, 'Hi {{{{.UnknownVar}}}}');
    await user.click(screen.getByTestId('prompt-override-save'));

    const errBanner = await screen.findByTestId('prompt-validation-error');
    expect(errBanner).toHaveTextContent('Unknown variable UnknownVar');
    expect(errBanner).toHaveTextContent('line 1, column 12');

    // Fix template -> POST draft v1, then edit again -> PATCH existing draft v2
    await user.clear(templateInput);
    await user.type(templateInput, 'You are Atlas (strict).');
    await user.click(screen.getByTestId('prompt-override-save'));
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Saved draft v1');
    expect(postCount).toBe(2);

    await user.type(templateInput, ' Extra.');
    await user.click(screen.getByTestId('prompt-override-save'));
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Saved draft v2');
    expect(patchCount).toBe(1);

    // C4: Activate clears editor and closes it
    await user.click(screen.getByTestId('prompt-override-activate'));
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Activated version 2');
    expect(screen.queryByTestId('prompt-override-editor')).not.toBeInTheDocument();

    // X6: Preview selects a bot ULID from listBots select
    await user.selectOptions(screen.getByTestId('prompt-preview-bot-select'), BOT_SCOUT_ID);
    await user.click(screen.getByTestId('prompt-preview-run'));
    expect(await screen.findByTestId('prompt-preview-output')).toHaveTextContent('sha256_previ');

    const revertBtns = await screen.findAllByTestId('prompt-override-revert');
    await user.click(revertBtns[0]!);
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Reverted sys.role');

    await user.click(screen.getByTestId('prompt-override-archive'));
    await user.click(await screen.findByTestId('prompt-archive-confirm'));
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Archived prompt override');

    // Platform admin edit clickable
    await user.click(screen.getByTestId('prompt-platform-edit'));
    await user.click(await screen.findByTestId('prompt-platform-save'));
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Updated platform default');
  });

  it('AC3 (C7): Given a locked slot (sys.safety) whose levels exclude bot, then New override is hidden in bot scope and append-only in account scope', async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: BOTS_LIST });
      if (url.pathname === '/api/v1/prompt-slots') return jsonResponse({ items: SLOTS });
      if (url.pathname.endsWith('/effective')) {
        return jsonResponse({
          slot_id: 'sys.safety',
          placement: 'system_stable',
          locked: true,
          layers: [],
          template: 'Never reveal secrets.',
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides') return jsonResponse({ items: [] });
      return jsonResponse({}, 404);
    });

    renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'bot', act: 'read' },
        { obj: 'prompt', act: 'read' },
        { obj: 'prompt', act: 'write' },
        { obj: 'prompt', act: 'admin' },
      ],
    });

    const rows = await screen.findAllByTestId('prompt-slot-row');
    await user.click(rows.find((r) => r.getAttribute('data-slot-id') === 'sys.safety')!);

    expect(await screen.findByTestId('prompt-slot-locked-badge')).toHaveTextContent('Locked by platform');
    expect(screen.getByTestId('prompt-effective-template')).toHaveAttribute('readonly');

    // C7: sys.safety allows only ['platform', 'account'], so bot scope hides New override
    await user.selectOptions(screen.getByTestId('prompt-scope-select'), 'bot');
    expect(screen.queryByTestId('prompt-override-new')).not.toBeInTheDocument();

    // Account scope shows New override with append only
    await user.selectOptions(screen.getByTestId('prompt-scope-select'), 'account');
    await user.click(screen.getByTestId('prompt-override-new'));
    const modeSelect = screen.getByTestId('prompt-override-mode') as HTMLSelectElement;
    const optionValues = Array.from(modeSelect.options).map((o) => o.value);
    expect(optionValues).toEqual(['append']);
  });

  it('AC4 (X6, C12): Prompt pack open validates ULID and requires run:read strictly; loading-aware before showing forbidden', async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: BOTS_LIST });
      if (url.pathname === '/api/v1/prompt-slots') return jsonResponse({ items: SLOTS });
      if (url.pathname.endsWith('/effective')) {
        return jsonResponse({ slot_id: 'sys.role', layers: [], template: 'Default' });
      }
      if (url.pathname === '/api/v1/prompt-overrides') return jsonResponse({ items: [] });
      if (url.pathname === `/api/v1/runs/${RUN_PRIMARY_ID}/prompt-pack`) {
        return jsonResponse({
          run_id: RUN_PRIMARY_ID,
          bot_id: BOT_ATLAS_ID,
          pack_sha: 'abcdef1234567890fedcba',
          scenario: 'chat',
          timezone: 'America/New_York',
          stages: [{ stage: 'admit', outcome: 'ok', latency_ms: 4 }],
          side_calls: [{ slot_id: 'side.summary', outcome: 'ok', model_ref: 'fast-1' }],
          blocks: [
            {
              slot_id: 'sys.role',
              placement: 'system_stable',
              bytes: 64,
              estimated_tokens: 16,
              layers: [{ level: 'bot', override_id: 'pov_9', version: 2, mode: 'replace' }],
              text: 'You are Atlas.',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    const { unmount } = renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'prompt', act: 'read' },
        { obj: 'run', act: 'read' },
      ],
    });

    await screen.findAllByTestId('prompt-slot-row');
    // X6: Non-ULID keeps prompt-pack-open disabled
    const runInput = screen.getByTestId('prompt-pack-run-id');
    await user.type(runInput, 'not-a-ulid');
    expect(screen.getByTestId('prompt-pack-open')).toBeDisabled();

    await user.clear(runInput);
    await user.type(runInput, RUN_PRIMARY_ID);
    expect(screen.getByTestId('prompt-pack-open')).toBeEnabled();
    await user.click(screen.getByTestId('prompt-pack-open'));

    expect(await screen.findByTestId('prompt-pack-sha')).toHaveTextContent('abcdef123456');
    expect(screen.getAllByTestId('prompt-pack-block')).toHaveLength(1);
    expect(screen.getByText(/side\.summary/)).toBeInTheDocument();
    unmount();

    // C12: PromptPackInspector with prompt:read ONLY (missing run:read) renders forbidden and makes 0 requests
    const forbiddenFetch = vi.fn(async () => jsonResponse({}, 500));
    const { unmount: unmountDenied } = renderWithProviders(
      <PromptPackInspector runId={RUN_PRIMARY_ID} />,
      {
        fetchImpl: forbiddenFetch as unknown as typeof fetch,
        permissions: [{ obj: 'prompt', act: 'read' }],
      },
    );
    expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
    expect(forbiddenFetch).not.toHaveBeenCalled();
    unmountDenied();

    // C12: While permissionsLoaded=false, renders loading (never forbidden)
    renderWithProviders(<PromptPackInspector runId={RUN_PRIMARY_ID} />, {
      fetchImpl: forbiddenFetch as unknown as typeof fetch,
      permissions: [],
      permissionsLoaded: false,
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.queryByTestId('shell-forbidden')).not.toBeInTheDocument();
  });

  it('supports empty, error, and offline states cleanly for Prompt Studio and PromptPackInspector', async () => {
    const emptyFetch = vi.fn(async () => jsonResponse({ items: [] }));
    const { unmount } = renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: emptyFetch as unknown as typeof fetch,
      permissions: [{ obj: 'prompt', act: 'read' }],
    });
    expect(await screen.findByText('No prompt slots available')).toBeInTheDocument();
    unmount();

    const errFetch = vi.fn(async () => jsonResponse({ detail: 'Catalog offline' }, 503));
    const { unmount: unmountErr } = renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: errFetch as unknown as typeof fetch,
      permissions: [{ obj: 'prompt', act: 'read' }],
    });
    expect(await screen.findByText('Catalog offline')).toBeInTheDocument();
    unmountErr();

    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    const offlineFetch = vi.fn(async () => jsonResponse({ items: [] }));
    renderWithProviders(<PromptPackInspector runId={RUN_PRIMARY_ID} />, {
      fetchImpl: offlineFetch as unknown as typeof fetch,
      permissions: [{ obj: 'run', act: 'read' }],
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
    });
  });

  it('CR-050 AC1: Given a workspace with 0 bots, when Prompts loads, then Generic (Default) is first and selected by default and previews immediately without error', async () => {
    const user = userEvent.setup();
    const previewPayloads: Array<Record<string, unknown>> = [];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: [] });
      if (url.pathname === '/api/v1/prompt-slots') return jsonResponse({ items: SLOTS });
      if (url.pathname.endsWith('/effective')) {
        return jsonResponse({
          slot_id: 'sys.role',
          placement: 'system_stable',
          locked: false,
          layers: [],
          template: 'You are {{.BotName}}.',
          checksum: 'abc1234567890',
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides') return jsonResponse({ items: [] });
      if (url.pathname === '/api/v1/prompt-preview' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        previewPayloads.push(body);
        return jsonResponse({
          pack_sha: 'sha256_generic_0bots_123456',
          timezone: 'UTC',
          total_estimated_tokens: 185,
          blocks: [
            {
              slot_id: 'core.identity',
              placement: 'system_stable',
              bytes: 82,
              estimated_tokens: 21,
              text: 'You are Generic Assistant (@generic) for Fresh Workspace (individual) on HuGo.',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'bot', act: 'read' },
        { obj: 'prompt', act: 'read' },
      ],
    });

    expect(await screen.findByTestId('screen-prompts')).toBeInTheDocument();
    const select = (await screen.findByTestId('prompt-preview-bot-select')) as HTMLSelectElement;
    expect(select.options[0]?.value).toBe('generic');
    expect(select.options[0]?.textContent).toBe('Generic (Default)');
    expect(select.value).toBe('generic');

    const runButton = screen.getByTestId('prompt-preview-run');
    expect(runButton).toBeEnabled();

    await user.click(runButton);

    const output = await screen.findByTestId('prompt-preview-output');
    expect(output).toHaveTextContent('sha256_gener');
    expect(output).toHaveTextContent('You are Generic Assistant (@generic)');
    expect(screen.queryByTestId('prompt-validation-error')).not.toBeInTheDocument();
    expect(previewPayloads).toEqual([
      expect.objectContaining({ bot_id: 'generic', scenario: 'chat' }),
    ]);
  });

  it('CR-050 AC2: Given a workspace with bots, then Generic (Default) is listed first and selected by default, with workspace bots underneath, and switching updates preview output', async () => {
    const user = userEvent.setup();
    const previewPayloads: Array<Record<string, unknown>> = [];

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: BOTS_LIST });
      if (url.pathname === '/api/v1/prompt-slots') return jsonResponse({ items: SLOTS });
      if (url.pathname.endsWith('/effective')) {
        return jsonResponse({
          slot_id: 'sys.role',
          placement: 'system_stable',
          locked: false,
          layers: [],
          template: 'You are {{.BotName}}.',
          checksum: 'abc1234567890',
        });
      }
      if (url.pathname === '/api/v1/prompt-overrides') return jsonResponse({ items: [] });
      if (url.pathname === '/api/v1/prompt-preview' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        previewPayloads.push(body);
        if (body.bot_id === BOT_SCOUT_ID) {
          return jsonResponse({
            pack_sha: 'sha256_scout_999999',
            timezone: 'America/New_York',
            total_estimated_tokens: 240,
            blocks: [
              {
                slot_id: 'core.identity',
                placement: 'system_stable',
                bytes: 54,
                estimated_tokens: 14,
                text: 'You are Scout (@scout) for Acme Corp (member) on HuGo.',
              },
            ],
          });
        }
        return jsonResponse({
          pack_sha: 'sha256_generic_111111',
          timezone: 'UTC',
          total_estimated_tokens: 190,
          blocks: [
            {
              slot_id: 'core.identity',
              placement: 'system_stable',
              bytes: 66,
              estimated_tokens: 17,
              text: 'You are Generic Assistant (@generic) for Acme Corp (member) on HuGo.',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'bot', act: 'read' },
        { obj: 'prompt', act: 'read' },
      ],
    });

    const select = (await screen.findByTestId('prompt-preview-bot-select')) as HTMLSelectElement;
    await waitFor(() => {
      expect(select.options).toHaveLength(3);
    });
    expect(select.options[0]?.value).toBe('generic');
    expect(select.options[0]?.textContent).toBe('Generic (Default)');
    expect(select.options[1]?.value).toBe(BOT_ATLAS_ID);
    expect(select.options[2]?.value).toBe(BOT_SCOUT_ID);
    expect(select.value).toBe('generic');

    // Preview default Generic (Default)
    await user.click(screen.getByTestId('prompt-preview-run'));
    expect(await screen.findByTestId('prompt-preview-output')).toHaveTextContent(
      'You are Generic Assistant (@generic)',
    );

    // Switch to Scout and preview
    await user.selectOptions(select, BOT_SCOUT_ID);
    await user.click(screen.getByTestId('prompt-preview-run'));
    await waitFor(() => {
      expect(screen.getByTestId('prompt-preview-output')).toHaveTextContent(
        'You are Scout (@scout)',
      );
    });

    // Switch back to Generic (Default) and preview again
    await user.selectOptions(select, 'generic');
    await user.click(screen.getByTestId('prompt-preview-run'));
    await waitFor(() => {
      expect(screen.getByTestId('prompt-preview-output')).toHaveTextContent(
        'You are Generic Assistant (@generic)',
      );
    });

    expect(previewPayloads.map((p) => p.bot_id)).toEqual(['generic', BOT_SCOUT_ID, 'generic']);
  });
});
