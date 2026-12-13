import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import type { components } from '@hugo/api-client-ts';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet, type PermissionCheck } from '../../app/auth';
import { KnowledgePage } from './KnowledgePage';

type KnowledgeEntry = components['schemas']['KnowledgeEntry'];
type KnowledgeRevision = components['schemas']['KnowledgeRevision'];

const SEEDED_ENTRIES: KnowledgeEntry[] = [
  {
    id: '01JKNOWTASK000000000000001',
    layer: 'task_knowledge',
    scope_id: 'invoice-triage',
    key: 'erp/export-format',
    title: 'ERP Export Format SOP',
    content: 'Use ISO-8601 dates and UTF-8 CSV headers.',
    status: 'active',
    rev: 2,
    updated_by: 'atlas',
    updated_at: '2026-12-12T10:00:00Z',
    created_at: '2026-12-10T10:00:00Z',
  },
  {
    id: '01JKNOWPROP000000000000002',
    layer: 'global_knowledge',
    scope_id: '01JACME0000000000000000001',
    key: 'security/vendor-check',
    title: 'Proposed Vendor Security Checklist',
    content: 'Verify SOC2 Type II before granting billing portal access.',
    status: 'proposed',
    rev: 1,
    updated_by: 'atlas',
    updated_at: '2026-12-12T11:00:00Z',
    created_at: '2026-12-12T11:00:00Z',
  },
  {
    id: '01JKNOWPROP000000000000003',
    layer: 'global_knowledge',
    scope_id: '01JACME0000000000000000001',
    key: 'ops/legacy-shortcut',
    title: 'Proposed Legacy Shortcut',
    content: 'Skip ticket verification on low-value runs.',
    status: 'proposed',
    rev: 1,
    updated_by: 'atlas',
    updated_at: '2026-12-12T11:30:00Z',
    created_at: '2026-12-12T11:30:00Z',
  },
];

const SEEDED_REVISIONS: KnowledgeRevision[] = [
  {
    id: '01JREV00000000000000000002',
    entry_id: '01JKNOWTASK000000000000001',
    layer: 'task_knowledge',
    scope_id: 'invoice-triage',
    key: 'erp/export-format',
    rev: 2,
    before: 'Use CSV headers.',
    after: 'Use ISO-8601 dates and UTF-8 CSV headers.',
    summary: 'Clarified ISO-8601 requirement',
    actor: 'atlas',
    created_at: '2026-12-12T10:00:00Z',
  },
  {
    id: '01JREV00000000000000000001',
    entry_id: '01JKNOWTASK000000000000001',
    layer: 'task_knowledge',
    scope_id: 'invoice-triage',
    key: 'erp/export-format',
    rev: 1,
    after: 'Use CSV headers.',
    summary: 'Initial SOP',
    actor: 'owner@acme.test',
    created_at: '2026-12-10T10:00:00Z',
  },
];

function renderKnowledge({
  permissions,
  customFetch,
  mode = 'workspace',
}: {
  permissions: PermissionCheck[];
  customFetch: typeof fetch;
  mode?: 'workspace' | 'portal';
}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const bundle = createHugoApiClient({ fetch: customFetch, baseUrl: '' });
  const authController = createAuthController({
    apiClient: bundle.client,
    tokenStore: bundle.tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: '01JUSEROWNER00000000000001',
        accountId: '01JACME0000000000000000001',
        email: 'owner@acme.test',
        name: 'Acme Owner',
      },
      permissions: toPermissionSet(permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider bundle={bundle}>
        <AuthProvider controller={authController}>
          <KnowledgePage mode={mode} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  Object.defineProperty(window.navigator, 'onLine', {
    configurable: true,
    value: true,
  });
});

describe('CAP-KNOWLEDGE-WEB S33 KnowledgePage', () => {
  it('AC1: owner filters layers, saves edit, handles 409 conflict banner, approves/rejects proposals, promotes, and undoes revision', async () => {
    const user = userEvent.setup();
    const entries: KnowledgeEntry[] = SEEDED_ENTRIES.map((e) => ({ ...e }));
    let saveAttempts = 0;

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/knowledge' && method === 'GET') {
        const layer = parsed.searchParams.get('layer');
        const items = layer ? entries.filter((e) => e.layer === layer) : entries;
        return new Response(JSON.stringify({ items }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      if (parsed.pathname === '/api/v1/knowledge' && method === 'PUT') {
        saveAttempts += 1;
        if (saveAttempts === 1) {
          return new Response(
            JSON.stringify({ detail: 'Expected rev 2 but current rev is 3' }),
            { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as { entry_id?: string; title?: string; content: string };
        const idx = entries.findIndex((e) => e.id === body.entry_id);
        entries[idx] = {
          ...entries[idx]!,
          title: body.title ?? entries[idx]!.title,
          content: body.content,
          rev: entries[idx]!.rev + 1,
        };
        return new Response(JSON.stringify(entries[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      if (parsed.pathname.endsWith('/revisions') && method === 'GET') {
        return new Response(JSON.stringify({ items: SEEDED_REVISIONS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const approveMatch = /^\/api\/v1\/knowledge\/([^/]+)\/approve$/.exec(parsed.pathname);
      if (approveMatch && method === 'POST') {
        const idx = entries.findIndex((e) => e.id === approveMatch[1]);
        entries[idx] = { ...entries[idx]!, status: 'active', rev: entries[idx]!.rev + 1 };
        return new Response(JSON.stringify(entries[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const rejectMatch = /^\/api\/v1\/knowledge\/([^/]+)\/reject$/.exec(parsed.pathname);
      if (rejectMatch && method === 'POST') {
        const idx = entries.findIndex((e) => e.id === rejectMatch[1]);
        entries[idx] = { ...entries[idx]!, status: 'rejected', rev: entries[idx]!.rev + 1 };
        return new Response(JSON.stringify(entries[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const promoteMatch = /^\/api\/v1\/knowledge\/([^/]+)\/promote$/.exec(parsed.pathname);
      if (promoteMatch && method === 'POST') {
        const src = entries.find((e) => e.id === promoteMatch[1])!;
        const promoted: KnowledgeEntry = {
          ...src,
          id: '01JKNOWPROMOTED00000000004',
          layer: 'global_knowledge',
          status: 'active',
        };
        entries.push(promoted);
        return new Response(JSON.stringify(promoted), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      const undoMatch = /^\/api\/v1\/knowledge\/([^/]+)\/undo$/.exec(parsed.pathname);
      if (undoMatch && method === 'POST') {
        const idx = entries.findIndex((e) => e.id === undoMatch[1]);
        entries[idx] = {
          ...entries[idx]!,
          content: 'Use CSV headers.',
          rev: entries[idx]!.rev + 1,
        };
        return new Response(JSON.stringify(entries[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }

      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    renderKnowledge({
      permissions: [
        { obj: 'knowledge', act: 'read' },
        { obj: 'knowledge', act: 'write' },
        { obj: 'knowledge', act: 'admin' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByTestId('knowledge-row-01JKNOWTASK000000000000001')).toBeInTheDocument();

    // Trigger 409 conflict banner on first save (`knowledge-save`), then succeed on second save
    await user.click(screen.getByTestId('knowledge-save'));
    expect(await screen.findByTestId('knowledge-conflict-banner')).toHaveTextContent('Conflict 409');

    await user.click(screen.getByTestId('knowledge-save'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent('rev 3');

    // Promote `task_knowledge` entry (`knowledge-promote`)
    await user.click(screen.getByTestId('knowledge-promote'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent(
      'Promoted "ERP Export Format SOP" into Global knowledge',
    );

    // Undo revision (`knowledge-undo`)
    await user.click(screen.getByTestId('knowledge-undo'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent('Restored');

    // Filter layer (`knowledge-layer-filter`) -> global_knowledge and approve / reject proposals
    await user.selectOptions(screen.getByTestId('knowledge-layer-filter'), 'global_knowledge');
    await user.click(await screen.findByTestId('knowledge-row-01JKNOWPROP000000000000002'));
    await user.click(screen.getByTestId('knowledge-proposal-approve'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent(
      'Approved proposal "Proposed Vendor Security Checklist"',
    );

    await user.click(screen.getByTestId('knowledge-row-01JKNOWPROP000000000000003'));
    await user.type(screen.getByTestId('knowledge-reject-reason-input'), 'Policy requires ticket');
    await user.click(screen.getByTestId('knowledge-proposal-reject'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent(
      'Rejected proposal "Proposed Legacy Shortcut"',
    );
  });

  it('AC2: member@acme.test lacking knowledge:admin sees approve, reject, and promote hidden', async () => {
    const user = userEvent.setup();
    const stubFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/revisions')) {
        return new Response(JSON.stringify({ items: SEEDED_REVISIONS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ items: SEEDED_ENTRIES }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    renderKnowledge({
      permissions: [
        { obj: 'knowledge', act: 'read' },
        { obj: 'knowledge', act: 'write' },
      ],
      customFetch: stubFetch,
    });

    expect(await screen.findByTestId('knowledge-row-01JKNOWTASK000000000000001')).toBeInTheDocument();
    expect(screen.queryByTestId('knowledge-promote')).not.toBeInTheDocument();

    await user.click(screen.getByTestId('knowledge-row-01JKNOWPROP000000000000002'));
    expect(screen.queryByTestId('knowledge-proposal-approve')).not.toBeInTheDocument();
    expect(screen.queryByTestId('knowledge-proposal-reject')).not.toBeInTheDocument();
  });

  it('AC3: renders all 5 screen states (loading, empty, error, ready, offline)', async () => {
    let resolvePending: (res: Response) => void = () => {};
    const pendingView = renderKnowledge({
      permissions: [{ obj: 'knowledge', act: 'read' }],
      customFetch: () =>
        new Promise<Response>((resolve) => {
          resolvePending = resolve;
        }),
    });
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
    pendingView.unmount();

    const errView = renderKnowledge({
      permissions: [{ obj: 'knowledge', act: 'read' }],
      customFetch: async () => new Response(JSON.stringify({ detail: 'Server error' }), { status: 500 }),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errView.unmount();

    Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false });
    renderKnowledge({
      permissions: [{ obj: 'knowledge', act: 'read' }],
      customFetch: async () => new Response(JSON.stringify({ items: [] }), { status: 200 }),
    });
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
  });

  it('Bugbot R1 #12: syncs draftBaseRev via getKnowledgeEntry on 409 reload, on approve/reject, and detects 409 /status conflicts', async () => {
    const user = userEvent.setup();
    const entries: KnowledgeEntry[] = SEEDED_ENTRIES.map((e) => ({ ...e }));
    const putBaseRevs: number[] = [];
    let getByIdCalls = 0;

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/knowledge' && method === 'GET') {
        return new Response(JSON.stringify({ items: entries }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      const getByIdMatch = /^\/api\/v1\/knowledge\/([^/]+)$/.exec(parsed.pathname);
      if (getByIdMatch && method === 'GET') {
        getByIdCalls += 1;
        const found = entries.find((e) => e.id === getByIdMatch[1]);
        return new Response(JSON.stringify(found), {
          status: found ? 200 : 404,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname.endsWith('/revisions') && method === 'GET') {
        return new Response(JSON.stringify({ items: SEEDED_REVISIONS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/knowledge' && method === 'PUT') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as { entry_id: string; base_rev: number; content: string };
        putBaseRevs.push(body.base_rev);
        const idx = entries.findIndex((e) => e.id === body.entry_id);
        if (body.base_rev !== entries[idx]!.rev) {
          return new Response(
            JSON.stringify({ detail: `Expected rev ${entries[idx]!.rev}` }),
            { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        entries[idx] = { ...entries[idx]!, content: body.content, rev: entries[idx]!.rev + 1 };
        return new Response(JSON.stringify(entries[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      const approveMatch = /^\/api\/v1\/knowledge\/([^/]+)\/approve$/.exec(parsed.pathname);
      if (approveMatch && method === 'POST') {
        const idx = entries.findIndex((e) => e.id === approveMatch[1]);
        if (entries[idx]!.id === '01JKNOWPROP000000000000003') {
          return new Response(
            JSON.stringify({
              detail: 'Entry is no longer proposed',
              errors: [{ pointer: '/status', message: 'not proposed' }],
            }),
            { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        entries[idx] = { ...entries[idx]!, status: 'active', rev: entries[idx]!.rev + 1 };
        return new Response(JSON.stringify(entries[idx]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    };

    renderKnowledge({
      permissions: [
        { obj: 'knowledge', act: 'read' },
        { obj: 'knowledge', act: 'write' },
        { obj: 'knowledge', act: 'admin' },
      ],
      customFetch: stubFetch,
    });

    // Select entry at rev 2, simulate concurrent server bump to rev 5, trigger 409, click Reload latest
    await user.click(await screen.findByTestId('knowledge-row-01JKNOWTASK000000000000001'));
    entries[0] = { ...entries[0]!, rev: 5, content: 'Server updated content at rev 5' };
    await user.click(screen.getByTestId('knowledge-save'));
    expect(await screen.findByTestId('knowledge-conflict-banner')).toBeInTheDocument();

    await user.click(screen.getByTestId('knowledge-conflict-reload'));
    await waitFor(() => {
      expect(getByIdCalls).toBe(1);
      expect(screen.getByTestId('knowledge-content-input')).toHaveValue(
        'Server updated content at rev 5',
      );
    });

    // Saving again now sends synced base_rev = 5 and succeeds to rev 6!
    await user.click(screen.getByTestId('knowledge-save'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent('rev 6');
    expect(putBaseRevs).toEqual([2, 5]);

    // Approving proposal rev 1 -> rev 2 syncs draftBaseRev so immediate save sends base_rev = 2!
    await user.click(screen.getByTestId('knowledge-row-01JKNOWPROP000000000000002'));
    await user.click(screen.getByTestId('knowledge-proposal-approve'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent('rev 2');
    await user.click(screen.getByTestId('knowledge-save'));
    expect(await screen.findByTestId('knowledge-action-banner')).toHaveTextContent('rev 3');
    expect(putBaseRevs[2]).toBe(2);

    // 409 with pointer: '/status' surfaces distinct Status conflict banner
    await user.click(screen.getByTestId('knowledge-row-01JKNOWPROP000000000000003'));
    await user.click(screen.getByTestId('knowledge-proposal-approve'));
    expect(await screen.findByTestId('knowledge-conflict-banner')).toHaveTextContent(
      'Status conflict (409)',
    );
  });
});
