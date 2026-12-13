import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell } from '../../app/router';
import type { PermissionCheck } from '../../app/auth';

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
  { obj: 'conversation', act: 'read' },
  { obj: 'conversation', act: 'write' },
  { obj: 'registry', act: 'read' },
  { obj: 'entitlement', act: 'read' },
  { obj: 'self', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'self', act: 'read' },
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

describe('WEB-CREATE-BOT (S06 Create a bot)', () => {
  it('AC1: Proposes a bot from job description (newbot-describe-send), prefills from newbot-template, creates bot via newbot-accept with Idempotency-Key, and navigates to chat', async () => {
    const user = userEvent.setup();
    const createCalls: Array<{ body: unknown; idempotencyKey: string | null }> = [];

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
      if (url.pathname === '/api/v1/registry/plugins') {
        return jsonResponse({
          items: [
            {
              name: 'crm-starter',
              description: 'Registry starter for weekly CRM lead workflows',
              latest_version: '1.0.0',
            },
          ],
        });
      }
      if (url.pathname === '/api/v1/bots' && input.method === 'POST') {
        createCalls.push({
          body: await input.json(),
          idempotencyKey: input.headers.get('Idempotency-Key'),
        });
        return jsonResponse(
          { id: 'bot_created_1', name: 'crm-starter', version: 1 },
          201,
        );
      }
      if (url.pathname === '/api/v1/bots/bot_created_1/conversations' && input.method === 'POST') {
        return jsonResponse({ id: 'conv_start_1', title: 'Getting started' }, 201);
      }
      if (url.pathname === '/api/v1/bots/bot_created_1') {
        return jsonResponse({ id: 'bot_created_1', name: 'crm-starter', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_created_1/conversations') {
        return jsonResponse({ items: [{ id: 'conv_start_1', title: 'Getting started' }] });
      }
      if (url.pathname === '/api/v1/conversations/conv_start_1/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/bots/new'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-create-bot')).toBeInTheDocument();

    // 1. Describe a job -> shows proposal question cards (`newbot-describe-send`)
    await user.type(
      await screen.findByTestId('newbot-describe-input'),
      'Automate weekly CRM reporting',
    );
    await user.click(screen.getByTestId('newbot-describe-send'));
    expect(await screen.findByTestId('newbot-proposal-questions')).toBeInTheDocument();
    await user.click(screen.getByTestId('question-choice-1'));

    // 2. Pick a template (`newbot-template`) prefills name and instructions
    const templates = await screen.findAllByTestId('newbot-template');
    const regTemplate = templates.find(
      (t) => t.getAttribute('data-template-id') === 'reg-crm-starter',
    )!;
    await user.click(regTemplate);
    expect(screen.getByTestId('bot-name')).toHaveValue('crm-starter');

    // Pick avatar color
    const avatarBtns = screen.getAllByTestId('bot-avatar-pick');
    const skyBtn = avatarBtns.find((b) => b.getAttribute('data-avatar') === 'sky')!;
    await user.click(skyBtn);
    expect(skyBtn).toHaveAttribute('aria-pressed', 'true');

    // 3. Submit (`newbot-accept`) -> POST /api/v1/bots + navigates to new chat
    await user.click(screen.getByTestId('newbot-accept'));

    expect(await screen.findByTestId('screen-chat')).toBeInTheDocument();
    expect(history.location.pathname).toBe('/bots/bot_created_1/c/conv_start_1');
    expect(createCalls).toHaveLength(1);
    expect(createCalls[0]?.idempotencyKey).toMatch(/^bot-create-/);
    expect(createCalls[0]?.body).toMatchObject({
      name: 'crm-starter',
      avatar: 'sky',
    });
  });

  it('AC2: Shows inline plan-limit-banner with link to /portal/plan on 403 bot_limit without navigating away', async () => {
    const user = userEvent.setup();

    const stubFetch = vi.fn(async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return jsonResponse({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true });
      }
      if (url.pathname === '/api/v1/me') {
        return jsonResponse({ id: 'usr_globex', email: 'owner@globex.test', name: 'Globex' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return jsonResponse({ permissions: OWNER_PERMS });
      }
      if (url.pathname === '/api/v1/registry/plugins') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/bots' && input.method === 'POST') {
        return jsonResponse(
          {
            type: 'about:blank',
            title: 'Forbidden',
            status: 403,
            code: 'bot_limit',
            detail: 'Free plan allows at most 1 bot.',
          },
          403,
        );
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/bots/new'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    await user.type(await screen.findByTestId('bot-name'), 'second-bot');
    await user.click(screen.getByTestId('newbot-accept'));

    const banner = await screen.findByTestId('plan-limit-banner');
    expect(banner).toHaveTextContent('Free plan allows at most 1 bot.');
    expect(history.location.pathname).toBe('/bots/new');

    await user.click(screen.getByTestId('plan-limit-upgrade-link'));
    expect(await screen.findByTestId('screen-portal-plan')).toBeInTheDocument();
  });

  it('AC3: Imports a bot JSON file via newbot-import and opens the imported bot', async () => {
    const user = userEvent.setup();
    const importCalls: Array<{ body: unknown; idempotencyKey: string | null }> = [];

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
      if (url.pathname === '/api/v1/registry/plugins') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/bots/import' && input.method === 'POST') {
        importCalls.push({
          body: await input.json(),
          idempotencyKey: input.headers.get('Idempotency-Key'),
        });
        return jsonResponse(
          { id: 'bot_imported_1', name: 'imported-ops', version: 1 },
          201,
        );
      }
      if (url.pathname === '/api/v1/bots/bot_imported_1/conversations' && input.method === 'POST') {
        return jsonResponse({ id: 'conv_imp_1', title: 'Imported' }, 201);
      }
      if (url.pathname === '/api/v1/bots/bot_imported_1') {
        return jsonResponse({ id: 'bot_imported_1', name: 'imported-ops', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_imported_1/conversations') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/conversations/conv_imp_1/messages') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/bots/new'] });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('newbot-import')).toBeInTheDocument();
    const bundleFile = new File(
      [JSON.stringify({ name: 'imported-ops', instructions: 'Handle ops.' })],
      'ops.hugo-bot.json',
      { type: 'application/json' },
    );
    await user.upload(screen.getByTestId('newbot-import-input'), bundleFile);

    expect(await screen.findByTestId('screen-chat')).toBeInTheDocument();
    expect(history.location.pathname).toBe('/bots/bot_imported_1/c/conv_imp_1');
    expect(importCalls).toHaveLength(1);
    expect(importCalls[0]?.idempotencyKey).toMatch(/^bot-import-/);
  });

  it('AC4: Enforces bot:write permission gating and handles error retry + offline states', async () => {
    const user = userEvent.setup();

    // Viewer lacks bot:write -> shell-forbidden
    const viewerFetch = vi.fn(async (input: Request): Promise<Response> => {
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
      return jsonResponse({}, 404);
    });

    const { unmount } = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/new'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: viewerFetch }}
      />,
    );

    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    unmount();

    // Owner: registry error -> retry -> ready -> offline
    let failRegistry = true;
    const ownerFetch = vi.fn(async (input: Request): Promise<Response> => {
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
      if (url.pathname === '/api/v1/registry/plugins') {
        return failRegistry
          ? jsonResponse({ status: 503 }, 503)
          : jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/new'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: ownerFetch }}
      />,
    );

    const retryBtn = await screen.findByTestId('create-bot-error-retry');
    failRegistry = false;
    await user.click(retryBtn);
    expect(await screen.findByTestId('bot-name')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC6: Renders create-bot route inside WebAppShell with ui-version footer and template controls', async () => {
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
      if (url.pathname === '/api/v1/registry/plugins') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/bots/new'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-create-bot')).toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${STUB_BUILD_INFO.version}`);
    expect((await screen.findAllByTestId('newbot-template')).length).toBeGreaterThanOrEqual(1);
  });

  it('AC-R1c: Handles 403 bot_limit + model_policy_violation, gates upgrade link on entitlement:read, uses valid ask/auto/full modes with remounted QuestionCard, surfaces 403 template error, and falls back to panel without duplicate bot creation', async () => {
    const user = userEvent.setup();
    const createdBodies: Array<Record<string, unknown>> = [];
    let botPostOutcome: 'bot_limit' | 'policy_violation' | 'ok' = 'bot_limit';
    let registryStatus = 403;

    const permsWithoutEntitlement: readonly PermissionCheck[] = [
      { obj: 'bot', act: 'read' },
      { obj: 'bot', act: 'write' },
      { obj: 'conversation', act: 'read' },
      { obj: 'conversation', act: 'write' },
      { obj: 'registry', act: 'read' },
      { obj: 'self', act: 'read' },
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
        return jsonResponse({ permissions: permsWithoutEntitlement });
      }
      if (url.pathname === '/api/v1/registry/plugins') {
        if (registryStatus === 403) {
          return jsonResponse({ status: 403, detail: 'Forbidden' }, 403);
        }
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/bots' && input.method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        createdBodies.push(body);
        if (botPostOutcome === 'bot_limit') {
          return jsonResponse(
            { status: 403, code: 'bot_limit', detail: 'Plan bot cap reached (3/3).' },
            403,
          );
        }
        if (botPostOutcome === 'policy_violation') {
          return jsonResponse(
            {
              status: 403,
              code: 'model_policy_violation',
              detail: 'Model violates workspace policy.',
            },
            403,
          );
        }
        return jsonResponse({ id: 'bot_created_1', name: body.name, version: 1 }, 201);
      }
      if (url.pathname === '/api/v1/bots/bot_created_1/conversations' && input.method === 'POST') {
        return jsonResponse({ status: 500 }, 500);
      }
      if (url.pathname === '/api/v1/bots/bot_created_1') {
        return jsonResponse({ id: 'bot_created_1', name: 'billing-ops', version: 1 });
      }
      if (url.pathname === '/api/v1/bots/bot_created_1/grants') {
        return jsonResponse({ grants: [] });
      }
      if (url.pathname === '/api/v1/inference/models') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    });

    const history = createMemoryHistory({ initialEntries: ['/bots/new'] });
    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: stubFetch }}
      />,
    );

    // #23: HTTP 403 on registry templates renders error state with retry (not swallowed to [])
    const retryBtn = await screen.findByTestId('create-bot-error-retry');
    registryStatus = 200;
    await user.click(retryBtn);

    // #22: Proposal QuestionCard offers valid ask/auto/full modes & remounts on re-submit
    const describeInput = await screen.findByTestId('newbot-describe-input');
    await user.type(describeInput, 'Billing ops triage');
    await user.click(screen.getByTestId('newbot-describe-send'));
    await user.click(await screen.findByRole('button', { name: 'Auto-review' }));
    expect(screen.getByText('Approval: auto')).toBeInTheDocument();

    // Re-running describe remounts a fresh answerable QuestionCard
    await user.click(screen.getByTestId('newbot-describe-send'));
    const fullChoice = await screen.findByRole('button', { name: 'Full auto' });
    expect(fullChoice).toBeEnabled();
    await user.click(fullChoice);
    expect(screen.getByText('Approval: full')).toBeInTheDocument();

    // #6 & #26: HTTP 403 code: bot_limit shows plan-limit-banner, upgrade link hidden without entitlement:read
    await user.click(screen.getByTestId('newbot-accept'));
    expect(await screen.findByTestId('plan-limit-banner')).toHaveTextContent(
      'Plan bot cap reached (3/3).',
    );
    expect(screen.queryByTestId('plan-limit-upgrade-link')).not.toBeInTheDocument();

    // #6: HTTP 403 code: model_policy_violation surfaces exact Problem detail
    botPostOutcome = 'policy_violation';
    await user.click(screen.getByTestId('newbot-accept'));
    expect(await screen.findByTestId('create-bot-error')).toHaveTextContent(
      'Model violates workspace policy.',
    );

    // #22 & #24: Valid approval_mode 'full' sent; failed post-create conversation falls back to /bots/:id/panel
    botPostOutcome = 'ok';
    await user.click(screen.getByTestId('newbot-accept'));
    await waitFor(() => {
      expect(history.location.pathname).toBe('/bots/bot_created_1/panel');
    });
    expect(createdBodies[createdBodies.length - 1]?.approval_mode).toBe('full');
  });
});
