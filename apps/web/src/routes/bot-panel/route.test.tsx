import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell } from '../../app/router';
import type { PermissionCheck } from '../../app/auth';
import { BotPanelRoute, normalizeApprovalMode } from './index';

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
  { obj: 'bot', act: 'write' },
  { obj: 'computer', act: 'read' },
  { obj: 'self', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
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
    id: 'grok-text-only',
    provider: 'xai',
    display_name: 'Grok Text Only',
    context_window: 128000,
    vision: false,
    tool_calls: true,
    reasoning_effort: false,
    input_per_mtok_micros: 1000000,
    output_per_mtok_micros: 3000000,
  },
  {
    id: 'grok-2-vision-1212',
    provider: 'xai',
    display_name: 'Grok 2 Vision',
    context_window: 32768,
    vision: true,
    tool_calls: false,
    reasoning_effort: false,
    input_per_mtok_micros: 2000000,
    output_per_mtok_micros: 10000000,
  },
];

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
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

describe('WEB-BOT-PANEL (S05 Bot panel + CR-010 default_selection + CR-007 browser routing)', () => {
  it('AC1: Edits instructions, approval mode, model roles (filtering computer role to vision-only with xAI badges), default_selection, grants, placement, and export', async () => {
    const user = userEvent.setup();
    let botState: Record<string, unknown> = {
      id: 'bot_atlas',
      name: 'atlas',
      instructions: 'Initial Atlas instructions.',
      approval_mode: 'ask',
      placement: 'local',
      memory_on: true,
      default_selection: { mode: 'cloud' },
      models: {
        main: { engine: 'fake', model: 'fake-smart' },
        computer: { engine: 'fake', model: 'fake-smart' },
        approval: { engine: 'fake', model: 'fake-smart' },
        upkeep: { engine: 'fake', model: 'fake-smart' },
      },
      version: 1,
    };
    let grantsState: Array<{ kind: string; ref: string }> = [
      { kind: 'tool', ref: 'browser' },
      { kind: 'browser_routing', ref: 'cloud_stealth' },
    ];

    const idempotencyKeys: string[] = [];
    const exportedFiles: Array<{ filename: string; payload: Record<string, unknown> }> = [];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      const key = input.headers.get('Idempotency-Key');
      if (key) idempotencyKeys.push(key);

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
        if (input.method === 'PATCH') {
          const patch = (await input.json()) as Record<string, unknown>;
          botState = {
            ...botState,
            ...patch,
            version: Number(botState.version) + 1,
          };
          return jsonResponse(botState);
        }
        return jsonResponse(botState);
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/instructions') {
        const body = (await input.json()) as { instructions: string };
        botState = {
          ...botState,
          instructions: body.instructions,
          version: Number(botState.version) + 1,
        };
        return jsonResponse(botState);
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        if (input.method === 'PUT') {
          const body = (await input.json()) as { grants: Array<{ kind: string; ref: string }> };
          grantsState = body.grants;
          return jsonResponse({ grants: grantsState });
        }
        return jsonResponse({ grants: grantsState });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/placement') {
        const body = (await input.json()) as { placement: string; computer_id?: string | null };
        botState = {
          ...botState,
          placement: body.placement,
          computer_id: body.computer_id ?? null,
          version: Number(botState.version) + 1,
        };
        return jsonResponse(botState);
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/export') {
        return jsonResponse({
          name: 'atlas',
          instructions: botState.instructions,
          exported_at: '2026-12-12T00:00:00Z',
        });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      if (url.pathname === '/api/v1/computers') {
        return jsonResponse({
          items: [{ id: 'box_1', name: 'acme-box-1', state: 'running' }],
        });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({
      initialEntries: ['/bots/bot_atlas/panel'],
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
        screens={{
          S05: () => (
            <BotPanelRoute
              botId="bot_atlas"
              onExportDownloaded={(filename, payload) =>
                exportedFiles.push({ filename, payload })
              }
            />
          ),
        }}
      />,
    );

    // 1. Instructions tab
    const textarea = await screen.findByTestId('bot-instructions');
    expect(textarea).toHaveValue('Initial Atlas instructions.');
    await user.clear(textarea);
    await user.type(textarea, 'Updated Atlas instructions.');
    await user.click(screen.getByTestId('bot-instructions-save'));
    expect(await screen.findByTestId('bot-panel-feedback')).toHaveTextContent(
      'Instructions saved.',
    );

    // Change approval mode (`bot-mode-pick`) — OpenAPI BotApprovalMode: ask | auto | full
    await user.selectOptions(screen.getByTestId('bot-mode-pick'), 'auto');
    expect(await screen.findByTestId('bot-panel-feedback')).toHaveTextContent(
      'Approval mode saved (auto).',
    );

    // 2. Models tab (`panel-tab` -> Models)
    const tabs = screen.getAllByTestId('panel-tab');
    const modelsTab = tabs.find((t) => t.getAttribute('data-tab') === 'models')!;
    await user.click(modelsTab);

    // CR-010 default_selection (`bot-selection-default`)
    const defaultSelect = await screen.findByTestId('bot-selection-default');
    await user.selectOptions(defaultSelect, 'manual');
    expect(await screen.findByTestId('bot-panel-feedback')).toHaveTextContent(
      'Default model selection saved (MANUAL).',
    );

    // Vision-only filter on `computer` role & xAI badge
    const roleSelects = screen.getAllByTestId('bot-model-pick');
    const mainSelect = roleSelects.find((s) => s.getAttribute('data-role') === 'main')!;
    const computerSelect = roleSelects.find(
      (s) => s.getAttribute('data-role') === 'computer',
    )!;

    expect(mainSelect.textContent).toContain('Grok Text Only [xAI]');
    expect(computerSelect.textContent).not.toContain('Grok Text Only');
    expect(computerSelect.textContent).toContain('Grok 4 [xAI] · Vision');
    expect(computerSelect.textContent).toContain('Grok 2 Vision [xAI] · Vision');

    await user.selectOptions(computerSelect, 'xai/grok-4');
    expect(await screen.findByTestId('bot-panel-feedback')).toHaveTextContent(
      'Saved computer model (xai/grok-4).',
    );

    // 3. Permissions tab (`perm-toggle` + CR-007 `bot-browser-routing`)
    const permissionsTab = tabs.find(
      (t) => t.getAttribute('data-tab') === 'permissions',
    )!;
    await user.click(permissionsTab);

    expect(await screen.findByTestId('bot-browser-routing-badge')).toHaveTextContent(
      'Cloud stealth',
    );
    const toggles = screen.getAllByTestId('perm-toggle');
    const filesToggle = toggles.find(
      (t) => t.getAttribute('data-grant-ref') === 'files',
    )!;
    await user.click(filesToggle);
    expect(await screen.findByTestId('bot-panel-feedback')).toHaveTextContent(
      'Granted files.',
    );

    // 4. Placement tab (`bot-placement-pick` + `bot-export`)
    const placementTab = tabs.find(
      (t) => t.getAttribute('data-tab') === 'placement',
    )!;
    await user.click(placementTab);

    const placementSelect = await screen.findByTestId('bot-placement-pick');
    await user.selectOptions(placementSelect, 'cloud');
    expect(await screen.findByTestId('bot-panel-feedback')).toHaveTextContent(
      'Placement saved (cloud).',
    );

    await user.click(screen.getByTestId('bot-export'));
    expect(await screen.findByTestId('bot-export-ready')).toHaveTextContent(
      'atlas.hugo-bot.json',
    );
    expect(exportedFiles).toHaveLength(1);
    expect(exportedFiles[0]?.filename).toBe('atlas.hugo-bot.json');

    // Every mutating call carried an Idempotency-Key
    expect(idempotencyKeys.length).toBeGreaterThanOrEqual(5);

    // Clicking `bot-browser-routing` navigates to `/browser-backends?bot=bot_atlas`
    await user.click(permissionsTab);
    await user.click(await screen.findByTestId('bot-browser-routing'));
    await waitFor(() => {
      expect(history.location.pathname).toBe('/browser-backends');
      expect(history.location.search).toContain('bot=bot_atlas');
    });
  });

  it('AC2: Disables bot-selection-default under Auto Lockdown while showing policy lock badge', async () => {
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
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Owner text.',
          approval_mode: 'ask',
          placement: 'local',
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
        screens={{
          S05: () => (
            <BotPanelRoute
              botId="bot_atlas"
              modelLockMode="cloud_auto_only"
            />
          ),
        }}
      />,
    );

    const modelsTab = (await screen.findAllByTestId('panel-tab')).find(
      (t) => t.getAttribute('data-tab') === 'models',
    )!;
    await user.click(modelsTab);
    expect(await screen.findByTestId('bot-selection-lock-pill')).toHaveTextContent(
      'CLOUD (Managed)',
    );
    expect(screen.getByTestId('bot-selection-default')).toBeDisabled();
  });

  it('AC4: Given viewer@acme.test without bot:write, renders read-only bot panel and hides write buttons', async () => {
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
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Viewer read-only text.',
          approval_mode: 'ask',
          placement: 'local',
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('bot-instructions')).toBeDisabled();
    expect(screen.getByText('Read-only')).toBeInTheDocument();
    expect(screen.queryByTestId('bot-instructions-save')).not.toBeInTheDocument();
  });

  it('AC3: Handles empty (404), error (with retry recovery), and offline states cleanly', async () => {
    const user = userEvent.setup();
    let botStatus = 500;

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
      if (url.pathname === '/api/v1/bots/bot_missing') {
        return jsonResponse({ status: botStatus }, botStatus);
      }
      if (url.pathname === '/api/v1/bots/bot_missing/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_missing/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    // 500 -> error state with retry
    const retryBtn = await screen.findByTestId('bot-panel-error-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();

    // 404 -> empty ("Bot not found") state
    botStatus = 404;
    await user.click(retryBtn);
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });

    // Offline state
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC6: Mounts bot panel inside WebAppShell with ui-version footer and all 4 panel tabs', async () => {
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
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: SEEDED_MODELS });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-bot-panel')).toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    expect(await screen.findAllByTestId('panel-tab')).toHaveLength(4);
  });

  it('AC-R1a: Syncs bot.version after PUT grants, surfaces grants fetch errors with disabled toggles, and avoids double-prefixing model refs', async () => {
    const user = userEvent.setup();
    let failGrants = true;
    let botVersion = 3;
    const patchBaseVersions: Array<number | undefined> = [];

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
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'GET') {
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          placement: 'local',
          version: botVersion,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'PATCH') {
        const body = (await input.json()) as { base_version?: number };
        patchBaseVersions.push(body.base_version);
        botVersion = (body.base_version ?? botVersion) + 1;
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'full',
          placement: 'local',
          version: botVersion,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants' && input.method === 'GET') {
        if (failGrants) {
          return jsonResponse({ title: 'Server Error', status: 500 }, 500);
        }
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants' && input.method === 'PUT') {
        botVersion = 4;
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          placement: 'local',
          version: botVersion,
        });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({
          items: [
            {
              id: 'xai/grok-4',
              provider: 'xai',
              display_name: 'Grok 4',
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
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    // #8: Permissions tab shows error banner and disables toggles when grants fetch fails
    const tabs = await screen.findAllByTestId('panel-tab');
    const permissionsTab = tabs.find((t) => t.getAttribute('data-tab') === 'permissions')!;
    await user.click(permissionsTab);

    expect(await screen.findByTestId('bot-grants-error')).toBeInTheDocument();
    for (const toggle of screen.getAllByTestId('perm-toggle')) {
      expect(toggle).toHaveAttribute('aria-disabled', 'true');
    }

    // Retry succeeds -> toggles become enabled
    failGrants = false;
    await user.click(screen.getByTestId('bot-grants-retry'));
    await waitFor(() => {
      expect(screen.queryByTestId('bot-grants-error')).not.toBeInTheDocument();
      expect(screen.getAllByTestId('perm-toggle')[0]).not.toHaveAttribute('aria-disabled', 'true');
    });

    // #7: PUT grants updates Bot.version to 4 so subsequent PATCH uses base_version: 4
    await user.click(screen.getAllByTestId('perm-toggle')[0]!);
    expect(await screen.findByTestId('bot-panel-feedback')).toHaveTextContent('Granted');

    const instructionsTab = tabs.find((t) => t.getAttribute('data-tab') === 'instructions')!;
    await user.click(instructionsTab);
    await user.selectOptions(await screen.findByTestId('bot-mode-pick'), 'full');
    await waitFor(() => {
      expect(patchBaseVersions).toEqual([4]);
    });

    // #9: Models tab does not double-prefix `xai/xai/grok-4`
    const modelsTab = tabs.find((t) => t.getAttribute('data-tab') === 'models')!;
    await user.click(modelsTab);
    const mainSelect = screen
      .getAllByTestId('bot-model-pick')
      .find((s) => s.getAttribute('data-role') === 'main')!;
    const optionValues = Array.from(mainSelect.querySelectorAll('option')).map(
      (o) => o.value,
    );
    expect(optionValues).toContain('xai/grok-4');
    expect(optionValues).not.toContain('xai/xai/grok-4');

    // #5: Legacy server approval_mode strings map onto canonical ask | auto | full
    expect(normalizeApprovalMode('safe')).toBe('ask');
    expect(normalizeApprovalMode('ask_all')).toBe('ask');
    expect(normalizeApprovalMode('normal')).toBe('auto');
    expect(normalizeApprovalMode('full_auto')).toBe('full');
  });

  it('AC-R2b: Loads real tenant model profiles from GET /api/v1/model-profiles, disables PROFILE when none exist, and sends real profile ULIDs', async () => {
    const user = userEvent.setup();
    const patchBodies: Array<Record<string, unknown>> = [];
    let profilesResponse: Array<{ id: string; name: string; description: string }> = [];

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({
          permissions: [
            ...OWNER_PERMS,
            { obj: 'model_profile', act: 'read' },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'GET') {
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: { mode: 'cloud' },
          placement: 'local',
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'PATCH') {
        const body = (await input.json()) as Record<string, unknown>;
        patchBodies.push(body);
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: body.default_selection ?? { mode: 'cloud' },
          placement: 'local',
          version: patchBodies.length + 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({ items: profilesResponse });
      }
      return jsonResponse({}, 404);
    });

    // Case 1: Zero profiles -> PROFILE option disabled, never sends hardcoded 'profile_fast'
    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    const tabs1 = await screen.findAllByTestId('panel-tab');
    await user.click(tabs1.find((t) => t.getAttribute('data-tab') === 'models')!);
    const defaultSelect1 = await screen.findByTestId('bot-selection-default');
    const profileOption1 = defaultSelect1.querySelector('option[value="profile"]') as HTMLOptionElement;
    expect(profileOption1.disabled).toBe(true);
    expect(patchBodies).toHaveLength(0);
    unmount();

    // Case 2: Loaded server profiles -> PROFILE sends real ULID and allows switching profiles
    profilesResponse = [
      {
        id: '01J0PROF000000000000000010',
        name: 'Adaptive NEON',
        description: 'Default org routing',
      },
      {
        id: '01J0PROF000000000000000011',
        name: 'Deep Coding',
        description: 'High reasoning for engineering tasks',
      },
    ];

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    const tabs2 = await screen.findAllByTestId('panel-tab');
    await user.click(tabs2.find((t) => t.getAttribute('data-tab') === 'models')!);
    const defaultSelect2 = await screen.findByTestId('bot-selection-default');
    await waitFor(() => {
      const opt = defaultSelect2.querySelector('option[value="profile"]') as HTMLOptionElement;
      expect(opt.disabled).toBe(false);
    });

    await user.selectOptions(defaultSelect2, 'profile');
    await waitFor(() => expect(patchBodies).toHaveLength(1));
    expect(patchBodies[0]?.default_selection).toEqual({
      mode: 'profile',
      profile_id: '01J0PROF000000000000000010',
    });

    const profilePick = await screen.findByTestId('bot-selection-profile-pick');
    await user.selectOptions(profilePick, '01J0PROF000000000000000011');
    await waitFor(() => expect(patchBodies).toHaveLength(2));
    expect(patchBodies[1]?.default_selection).toEqual({
      mode: 'profile',
      profile_id: '01J0PROF000000000000000011',
    });
  });

  it('AC-R3a: Filters out other users/bots profiles and renders a disabled fallback option when saved profile_id is absent so picking the first option fires onChange', async () => {
    const user = userEvent.setup();
    const patchBodies: Array<Record<string, unknown>> = [];
    let currentDefaultSelection: Record<string, unknown> = {
      mode: 'profile',
      profile_id: '01J0MISSING000000000000099',
    };

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({
          permissions: [
            ...OWNER_PERMS,
            { obj: 'model_profile', act: 'read' },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'GET') {
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: currentDefaultSelection,
          placement: 'local',
          version: patchBodies.length + 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'PATCH') {
        const body = (await input.json()) as Record<string, unknown>;
        patchBodies.push(body);
        currentDefaultSelection =
          (body.default_selection as Record<string, unknown>) ?? currentDefaultSelection;
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: currentDefaultSelection,
          placement: 'local',
          version: patchBodies.length + 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({
          items: [
            {
              id: '01J0PROF000000000000000020',
              name: 'Org Standard',
              scope: 'account',
              owner_user_id: 'usr_other',
            },
            {
              id: '01J0PROF000000000000000021',
              name: 'My Personal Profile',
              scope: 'user',
              owner_user_id: 'usr_owner',
            },
            {
              id: '01J0PROF000000000000000022',
              name: 'Other User Private',
              scope: 'user',
              owner_user_id: 'usr_other',
            },
            {
              id: '01J0PROF000000000000000023',
              name: 'Atlas Dedicated',
              scope: 'bot',
              owner_user_id: 'usr_other',
              bot_id: 'bot_atlas',
            },
            {
              id: '01J0PROF000000000000000024',
              name: 'Other Bot Dedicated',
              scope: 'bot',
              owner_user_id: 'usr_owner',
              bot_id: 'bot_other',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    const tabs = await screen.findAllByTestId('panel-tab');
    await user.click(tabs.find((t) => t.getAttribute('data-tab') === 'models')!);

    const profilePick = (await screen.findByTestId(
      'bot-selection-profile-pick',
    )) as HTMLSelectElement;

    await waitFor(() => {
      const optionValues = Array.from(profilePick.options).map((o) => o.value);
      expect(optionValues).toEqual([
        '01J0MISSING000000000000099',
        '01J0PROF000000000000000020',
        '01J0PROF000000000000000021',
        '01J0PROF000000000000000023',
      ]);
    });

    // Disabled fallback option holds the missing saved profile_id so selecting availableProfiles[0] fires onChange
    expect(profilePick.value).toBe('01J0MISSING000000000000099');
    expect(profilePick.options[0]?.disabled).toBe(true);
    expect(profilePick.textContent).not.toContain('Other User Private');
    expect(profilePick.textContent).not.toContain('Other Bot Dedicated');

    await user.selectOptions(profilePick, '01J0PROF000000000000000020');
    await waitFor(() => expect(patchBodies).toHaveLength(1));
    expect(patchBodies[0]?.default_selection).toEqual({
      mode: 'profile',
      profile_id: '01J0PROF000000000000000020',
    });
  });

  it('AC-R4a: Matches bot-scoped model profiles against canonical bot.id ULID when mounted on a bot-name route (/bots/atlas/panel)', async () => {
    const user = userEvent.setup();
    const canonicalBotId = '01J0SEED0000000000000B0T01';
    const patchBodies: Array<Record<string, unknown>> = [];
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
        return jsonResponse({
          permissions: [
            ...OWNER_PERMS,
            { obj: 'model_profile', act: 'read' },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/atlas' && input.method === 'GET') {
        return jsonResponse({
          id: canonicalBotId,
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: { mode: 'cloud' },
          placement: 'local',
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/bots/atlas' && input.method === 'PATCH') {
        const body = (await input.json()) as Record<string, unknown>;
        patchBodies.push(body);
        return jsonResponse({
          id: canonicalBotId,
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: body.default_selection ?? { mode: 'cloud' },
          placement: 'local',
          version: patchBodies.length + 1,
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/model-profiles') {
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
              scope: 'bot',
              owner_user_id: 'usr_other',
              bot_id: canonicalBotId,
            },
            {
              id: '01J0PROF000000000000000041',
              name: 'Different Bot ULID',
              scope: 'bot',
              owner_user_id: 'usr_owner',
              bot_id: '01J0SEED0000000000000B0T99',
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    const tabs = await screen.findAllByTestId('panel-tab');
    await user.click(tabs.find((t) => t.getAttribute('data-tab') === 'models')!);

    const defaultSelect = await screen.findByTestId('bot-selection-default');
    await waitFor(() => {
      const opt = defaultSelect.querySelector('option[value="profile"]') as HTMLOptionElement;
      expect(opt.disabled).toBe(false);
    });

    expect(modelProfileBotIdQueries).toEqual([canonicalBotId]);

    await user.selectOptions(defaultSelect, 'profile');
    await waitFor(() => expect(patchBodies).toHaveLength(1));
    expect(patchBodies[0]?.default_selection).toEqual({
      mode: 'profile',
      profile_id: '01J0PROF000000000000000040',
    });

    const profilePick = (await screen.findByTestId(
      'bot-selection-profile-pick',
    )) as HTMLSelectElement;
    expect(Array.from(profilePick.options).map((o) => o.value)).toEqual([
      '01J0PROF000000000000000040',
    ]);
    expect(profilePick.textContent).not.toContain('Different Bot ULID');
  });

  it('AC-R5a: Defers GET /api/v1/model-profiles until canonical bot.id resolves so bot-name routes never send ?bot_id=atlas', async () => {
    const user = userEvent.setup();
    const canonicalBotId = '01J0SEED0000000000000B0T01';
    const modelProfileBotIdQueries: Array<string | null> = [];
    const botGate: { release?: () => void } = {};

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({
          permissions: [
            ...OWNER_PERMS,
            { obj: 'model_profile', act: 'read' },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/atlas' && input.method === 'GET') {
        await new Promise<void>((resolve) => {
          botGate.release = resolve;
        });
        return jsonResponse({
          id: canonicalBotId,
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: { mode: 'cloud' },
          placement: 'local',
          version: 1,
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        const requestedBotId = url.searchParams.get('bot_id');
        modelProfileBotIdQueries.push(requestedBotId);
        if (requestedBotId !== canonicalBotId) {
          return jsonResponse({ status: 404, code: 'not_found' }, 404);
        }
        return jsonResponse({
          items: [
            {
              id: '01J0PROF000000000000000050',
              name: 'Deferred ULID Profile',
              scope: 'bot',
              owner_user_id: 'usr_owner',
              bot_id: canonicalBotId,
            },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/atlas/panel'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    // Wait until bot detail request is in-flight; model-profiles must NOT have been fetched with bot_id=atlas
    await waitFor(() => expect(botGate.release).toBeDefined());
    expect(modelProfileBotIdQueries).toEqual([]);

    botGate.release?.();

    const tabs = await screen.findAllByTestId('panel-tab');
    await user.click(tabs.find((t) => t.getAttribute('data-tab') === 'models')!);

    const defaultSelect = await screen.findByTestId('bot-selection-default');
    await waitFor(() => {
      const opt = defaultSelect.querySelector('option[value="profile"]') as HTMLOptionElement;
      expect(opt.disabled).toBe(false);
    });
    expect(modelProfileBotIdQueries).toEqual([canonicalBotId]);
  });

  it('CR-037: displays JEV Dip badge on Auto/Custom Profile, lists Cost Savings JEV profile, and shows Direct · No JEV dip model picker in manual mode', async () => {
    const user = userEvent.setup();
    const patchBodies: Array<Record<string, unknown>> = [];
    let currentDefaultSelection: Record<string, unknown> = { mode: 'cloud' };

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_owner', email: 'owner@acme.test', name: 'Owner' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({
          permissions: [
            ...OWNER_PERMS,
            { obj: 'model_profile', act: 'read' },
            { obj: 'user_jev', act: 'read' },
            { obj: 'user_byok', act: 'read' },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'GET') {
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: currentDefaultSelection,
          placement: 'local',
          version: patchBodies.length + 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas' && input.method === 'PATCH') {
        const body = (await input.json()) as Record<string, unknown>;
        patchBodies.push(body);
        if (body.default_selection && typeof body.default_selection === 'object') {
          currentDefaultSelection = body.default_selection as Record<string, unknown>;
        }
        return jsonResponse({
          id: 'bot_atlas',
          name: 'atlas',
          instructions: 'Initial.',
          approval_mode: 'ask',
          default_selection: currentDefaultSelection,
          placement: 'local',
          version: patchBodies.length + 1,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_atlas/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/model-profiles') {
        return jsonResponse({ profiles: [] });
      }
      if (url.pathname === '/api/v1/me/jev') {
        return jsonResponse({
          account_id: 'acc_acme',
          account_kind: 'org',
          jev_enabled: true,
          dip_fee_micros: 500,
          dip_price_per_1k_usd: '$0.5000',
          can_manage_personal_profiles: true,
          personal_profiles_policy_notice: 'Allowed.',
          platform_profiles: [
            {
              id: '01J0000000000000000JEV0002',
              scope: 'platform',
              slug: 'cost-savings',
              display_name: 'Cost Savings',
              description: 'Save cost with JEV.',
              is_system: false,
              enabled: true,
              cost_weight: 85,
              quality_weight: 10,
              latency_weight: 5,
              simple_max_chars: 800,
              complex_min_chars: 4000,
              max_cost_tier: 'standard',
              candidate_models: [],
              routing_rules: { prefer_byok: true },
              version: 1,
              created_at: '2026-12-14T00:00:00Z',
              updated_at: '2026-12-14T00:00:00Z',
            },
          ],
          team_profiles: [],
          personal_profiles: [],
        });
      }
      if (url.pathname === '/api/v1/me/available-models') {
        return jsonResponse({
          account_id: 'acc_acme',
          account_name: 'Acme',
          account_kind: 'org',
          user_id: 'usr_owner',
          user_display_name: 'Owner',
          team_token_available: true,
          team_byok_available: true,
          bifrost_boundary_note: '',
          hugo_inference: [
            {
              model_ref: 'cloud:google/gemini-2.5-flash',
              display_name: 'Gemini 2.5 Flash',
              provider: 'google',
              provider_display_name: 'Google',
              tier: 'hugo_inference',
              routing_plane: 'cloud_bifrost',
              enabled: true,
              supports_tools: true,
              supports_vision: true,
              context_window: 1000000,
            },
          ],
          team_org: [
            {
              model_ref: 'team_byok:openai/gpt-4o-mini',
              display_name: 'GPT-4o Mini',
              provider: 'openai',
              provider_display_name: 'OpenAI',
              tier: 'team_org',
              routing_plane: 'direct_provider',
              enabled: true,
              supports_tools: true,
              supports_vision: true,
              context_window: 128000,
            },
          ],
          personal_byok: [],
        });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ models: [] });
      }
      return jsonResponse({});
    });

    const history = createMemoryHistory({ initialEntries: ['/bots/bot_atlas/panel'] });
    render(
      <WebAppShell
        history={history}
        buildInfo={STUB_BUILD_INFO}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    const tabs = await screen.findAllByTestId('panel-tab');
    await user.click(tabs.find((t) => t.getAttribute('data-tab') === 'models')!);

    // In Auto (cloud) mode, JEV Dip pill is visible.
    expect(await screen.findByTestId('bot-selection-dip-badge')).toHaveTextContent(
      'JEV Dip · $0.5000 / 1k dips',
    );

    // Switch to Custom Routing Profile -> Cost Savings JEV profile is selectable.
    const defaultSelect = await screen.findByTestId('bot-selection-default');
    await user.selectOptions(defaultSelect, 'profile');
    const profilePick = await screen.findByTestId('bot-selection-profile-pick');
    expect(profilePick).toHaveTextContent('Cost Savings (Platform · JEV Dip)');

    // Switch to Direct Model (manual) -> badge shows Direct · No JEV dip and direct model picker works.
    await user.selectOptions(defaultSelect, 'manual');
    expect(await screen.findByTestId('bot-selection-dip-badge')).toHaveTextContent(
      'Direct · No JEV dip',
    );
    const directPick = await screen.findByTestId('bot-selection-direct-model-pick');
    await user.selectOptions(directPick, 'team_byok:openai/gpt-4o-mini');
    await waitFor(() =>
      expect(patchBodies[patchBodies.length - 1]?.default_selection).toEqual({
        mode: 'manual',
        model_ref: 'team_byok:openai/gpt-4o-mini',
      }),
    );
  });
});
