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
  },
) {
  const bundle = createHugoApiClient({ fetch: opts.fetchImpl });
  const auth = createAuthController({
    apiClient: bundle.client,
    tokenStore: createMemoryTokenStore(),
    initialState: {
      status: 'authenticated',
      user: { id: 'usr_owner', email: 'owner@acme.test', name: 'Owner', accountId: 'acct_acme' },
      permissions: new Set(opts.permissions.map((p) => `${p.obj}:${p.act}`)),
      permissionsLoaded: true,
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
    max_bytes: 2048,
    default_template: 'Never reveal secrets.',
    vars: [],
  },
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

  it('AC2: Given owner creating a draft with unknown variable, when saved, then validation error with line/column renders; fixing activates, previews, reverts, and archives', async () => {
    const user = userEvent.setup();
    let created = false;
    let activated = false;

    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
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
        return jsonResponse({
          items: created
            ? [
                {
                  id: 'pov_2',
                  scope_kind: 'bot',
                  scope_id: 'atlas',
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
            scope_id: 'atlas',
            slot_id: 'sys.role',
            mode: 'replace',
            status: 'draft',
            version: 1,
            template: body.template,
          },
          201,
        );
      }
      if (url.pathname === '/api/v1/prompt-overrides/pov_2/activate' && input.method === 'POST') {
        activated = true;
        return jsonResponse({
          id: 'pov_2',
          scope_kind: 'bot',
          scope_id: 'atlas',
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
          scope_id: 'atlas',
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

    renderWithProviders(<PromptStudioScreen initialBotId="atlas" initialScope="bot" />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [
        { obj: 'prompt', act: 'read' },
        { obj: 'prompt', act: 'write' },
        { obj: 'prompt', act: 'admin' },
        { obj: 'platform', act: 'admin' },
      ],
    });

    const rows = await screen.findAllByTestId('prompt-slot-row');
    await user.click(rows.find((r) => r.getAttribute('data-slot-id') === 'sys.role')!);

    // Switch scope check
    await user.selectOptions(screen.getByTestId('prompt-scope-select'), 'bot');

    // Open draft editor and trigger 422 validation error with line/column
    await user.click(screen.getByTestId('prompt-override-new'));
    const templateInput = screen.getByTestId('prompt-override-template');
    await user.clear(templateInput);
    await user.type(templateInput, 'Hi {{{{.UnknownVar}}}}');
    await user.click(screen.getByTestId('prompt-override-save'));

    const errBanner = await screen.findByTestId('prompt-validation-error');
    expect(errBanner).toHaveTextContent('Unknown variable UnknownVar');
    expect(errBanner).toHaveTextContent('line 1, column 12');

    // Fix template, save draft, activate, preview, revert, and archive
    await user.clear(templateInput);
    await user.type(templateInput, 'You are Atlas (strict).');
    await user.click(screen.getByTestId('prompt-override-save'));
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Saved draft v1');

    await user.click(screen.getByTestId('prompt-override-activate'));
    expect(await screen.findByTestId('prompt-status-banner')).toHaveTextContent('Activated version 2');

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

  it('AC3: Given a locked slot (sys.safety), when selected, then Locked by platform label is shown and mode offers append only', async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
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
        { obj: 'prompt', act: 'read' },
        { obj: 'prompt', act: 'write' },
        { obj: 'prompt', act: 'admin' },
      ],
    });

    const rows = await screen.findAllByTestId('prompt-slot-row');
    await user.click(rows.find((r) => r.getAttribute('data-slot-id') === 'sys.safety')!);

    expect(await screen.findByTestId('prompt-slot-locked-badge')).toHaveTextContent('Locked by platform');
    expect(screen.getByTestId('prompt-effective-template')).toHaveAttribute('readonly');

    await user.click(screen.getByTestId('prompt-override-new'));
    const modeSelect = screen.getByTestId('prompt-override-mode') as HTMLSelectElement;
    const optionValues = Array.from(modeSelect.options).map((o) => o.value);
    expect(optionValues).toEqual(['append']);
  });

  it('AC4: Given a completed run, when opening prompt pack inspector, then pack SHA, stages, side calls, and per-slot blocks render', async () => {
    const user = userEvent.setup();
    const fetchMock = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/prompt-slots') return jsonResponse({ items: SLOTS });
      if (url.pathname.endsWith('/effective')) {
        return jsonResponse({ slot_id: 'sys.role', layers: [], template: 'Default' });
      }
      if (url.pathname === '/api/v1/prompt-overrides') return jsonResponse({ items: [] });
      if (url.pathname === '/api/v1/runs/run_99/prompt-pack') {
        return jsonResponse({
          run_id: 'run_99',
          bot_id: 'atlas',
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

    renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: fetchMock as unknown as typeof fetch,
      permissions: [{ obj: 'prompt', act: 'read' }],
    });

    await screen.findAllByTestId('prompt-slot-row');
    await user.type(screen.getByTestId('prompt-pack-run-id'), 'run_99');
    await user.click(screen.getByTestId('prompt-pack-open'));

    expect(await screen.findByTestId('prompt-pack-sha')).toHaveTextContent('abcdef123456');
    expect(screen.getAllByTestId('prompt-pack-block')).toHaveLength(1);
    expect(screen.getByText(/side\.summary/)).toBeInTheDocument();
  });

  it('supports empty, error, and offline states cleanly for Prompt Studio and PromptPackInspector', async () => {
    // Empty state
    const emptyFetch = vi.fn(async () => jsonResponse({ items: [] }));
    const { unmount } = renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: emptyFetch as unknown as typeof fetch,
      permissions: [{ obj: 'prompt', act: 'read' }],
    });
    expect(await screen.findByText('No prompt slots available')).toBeInTheDocument();
    unmount();

    // Error state
    const errFetch = vi.fn(async () => jsonResponse({ detail: 'Catalog offline' }, 503));
    const { unmount: unmountErr } = renderWithProviders(<PromptStudioScreen />, {
      fetchImpl: errFetch as unknown as typeof fetch,
      permissions: [{ obj: 'prompt', act: 'read' }],
    });
    expect(await screen.findByText('Catalog offline')).toBeInTheDocument();
    unmountErr();

    // Offline state
    Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
    const offlineFetch = vi.fn(async () => jsonResponse({ items: [] }));
    renderWithProviders(<PromptPackInspector runId="run_off" />, {
      fetchImpl: offlineFetch as unknown as typeof fetch,
      permissions: [{ obj: 'prompt', act: 'read' }],
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
    });
  });
});
