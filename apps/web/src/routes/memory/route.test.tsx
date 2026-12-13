import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import type { components } from '@hugo/api-client-ts';
import { WebAppShell } from '../../app/router';
import type { UiBuildInfo } from '../../lib/buildinfo';

type MemoryFile = components['schemas']['MemoryFile'];
type MemoryJournalEntry = components['schemas']['MemoryJournalEntry'];
type KnowledgeEntry = components['schemas']['KnowledgeEntry'];

const STUB_BUILD_INFO: UiBuildInfo = {
  version: '0.1.0.10.abc1234',
  baseVersion: '0.1.0',
  build: '10',
  commit: 'abc1234',
  shortHash: 'abc1234',
  buildDate: '2026-12-12T00:00:00Z',
};

const OWNER_PERMISSIONS = [
  'bot:read',
  'bot:write',
  'memory:read',
  'memory:write',
  'knowledge:read',
  'knowledge:write',
  'knowledge:admin',
  'self:read',
  'self:write',
];

const MEMBER_PERMISSIONS = [
  'bot:read',
  'memory:read',
  'memory:write',
  'knowledge:read',
  'knowledge:write',
  'self:read',
];

const VIEWER_PERMISSIONS = ['bot:read', 'memory:read', 'knowledge:read', 'self:read', 'self:write'];

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

function renderMemory(options: {
  fetch: (input: Request) => Promise<Response>;
  permissions?: string[];
  email?: string;
  botId?: string;
}) {
  const botId = options.botId ?? 'atlas';
  const history = createMemoryHistory({ initialEntries: [`/bots/${botId}/memory`] });
  const perms = options.permissions ?? OWNER_PERMISSIONS;
  const email = options.email ?? 'owner@acme.test';

  const wrappedFetch = async (input: Request): Promise<Response> => {
    const url = new URL(input.url, 'http://localhost');
    if (url.pathname === '/api/v1/healthz') {
      return jsonResponse({ version: STUB_BUILD_INFO.version, status: 'ok', services: [] });
    }
    if (url.pathname === '/api/v1/me') {
      return jsonResponse({ id: 'usr_1', email, name: 'Test User' });
    }
    if (url.pathname === '/api/v1/me/permissions') {
      return jsonResponse({ permissions: perms });
    }
    return options.fetch(input);
  };

  return {
    history,
    ...render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={history}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: wrappedFetch, allowCookieRefresh: false }}
      />,
    ),
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
});

describe('WEB-MEMORY (S18) /bots/$botId/memory', () => {
  it('AC1 & AC2: saves new revision, surfaces 409 conflict notice if bot wrote meanwhile, and restores previous content via memory-undo', async () => {
    const user = userEvent.setup();
    let currentFile: MemoryFile = {
      bot_id: 'atlas',
      path: 'MEMORY.md',
      content: 'Initial bot fact',
      rev: 1,
      updated_at: '2026-12-12T10:00:00Z',
    };
    let journal: MemoryJournalEntry[] = [
      {
        id: 'jrn_1',
        bot_id: 'atlas',
        path: 'MEMORY.md',
        before: '',
        after: 'Initial bot fact',
        run_id: 'run_seed_1',
        actor: 'bot:atlas',
        created_at: '2026-12-12T10:00:00Z',
      },
    ];
    let forceConflictOnce = false;

    renderMemory({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();

        if (url.pathname === '/api/v1/bots/atlas' && method === 'GET') {
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: true });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory' && method === 'GET') {
          return jsonResponse({ items: [currentFile] });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file' && method === 'GET') {
          return jsonResponse(currentFile);
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file' && method === 'PUT') {
          const body = (await input.json()) as { content: string; base_rev: number };
          if (forceConflictOnce) {
            forceConflictOnce = false;
            return jsonResponse(
              {
                title: 'Conflict',
                status: 409,
                code: 'conflict',
                detail: 'Bot wrote rev 3 meanwhile; reload before saving.',
              },
              409,
            );
          }
          const prevContent = currentFile.content;
          currentFile = {
            ...currentFile,
            content: body.content,
            rev: currentFile.rev + 1,
            updated_at: '2026-12-12T11:00:00Z',
          };
          journal = [
            ...journal,
            {
              id: `jrn_${currentFile.rev}`,
              bot_id: 'atlas',
              path: 'MEMORY.md',
              before: prevContent,
              after: body.content,
              run_id: 'run_edit_2',
              actor: 'person:usr_1',
              created_at: '2026-12-12T11:00:00Z',
            },
          ];
          return jsonResponse(currentFile);
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/undo' && method === 'POST') {
          currentFile = {
            ...currentFile,
            content: 'Initial bot fact',
            rev: currentFile.rev + 1,
            updated_at: '2026-12-12T11:05:00Z',
          };
          return jsonResponse(currentFile);
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/journal' && method === 'GET') {
          return jsonResponse({ items: journal });
        }
        if (url.pathname === '/api/v1/knowledge' && method === 'GET') {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    const editor = await screen.findByTestId('memory-editor');
    expect(editor).toHaveValue('Initial bot fact');

    // AC1 (happy): edit and click memory-save -> new revision saved.
    await user.clear(editor);
    await user.type(editor, 'Updated human note');
    await user.click(screen.getByTestId('memory-save'));

    expect(await screen.findByTestId('memory-save-notice')).toHaveTextContent('rev 2');
    expect(editor).toHaveValue('Updated human note');

    // AC1 (conflict): 409 conflict with /base_rev pointer renders memory-conflict-notice.
    forceConflictOnce = true;
    await user.type(editor, ' stale edit');
    await user.click(screen.getByTestId('memory-save'));
    expect(await screen.findByTestId('memory-conflict-notice')).toHaveTextContent(
      'Bot wrote rev 3 meanwhile',
    );

    // AC2: memory-undo restores previous content.
    await user.click(screen.getByTestId('memory-undo'));
    await waitFor(() => {
      expect(screen.getByTestId('memory-editor')).toHaveValue('Initial bot fact');
    });
    expect(await screen.findByTestId('memory-save-notice')).toHaveTextContent(
      'Previous content restored',
    );
  });

  it('AC5: exercises memory-toggle, multi-layer memory-layer-tab (agent/task/global), and memory-journal-open revision diff', async () => {
    const user = userEvent.setup();
    let memoryOn = true;

    const agentEntry: KnowledgeEntry = {
      id: 'kn_agent_1',
      layer: 'agent_knowledge',
      scope_id: 'atlas',
      key: 'style/tone',
      title: 'Concise tone',
      content: 'Prefer concise bullet points.',
      status: 'active',
      rev: 2,
      source_run_id: 'run_k_1',
      updated_by: 'bot:atlas',
      updated_at: '2026-12-12T10:30:00Z',
      created_at: '2026-12-12T09:00:00Z',
    };
    const taskEntry: KnowledgeEntry = {
      id: 'kn_task_1',
      layer: 'task_knowledge',
      scope_id: 'triage',
      key: 'playbook/triage',
      title: 'Incident triage checklist',
      content: 'Check status page first.',
      status: 'active',
      rev: 1,
      updated_by: 'person:usr_1',
      updated_at: '2026-12-12T10:35:00Z',
      created_at: '2026-12-12T10:35:00Z',
    };
    const globalEntry: KnowledgeEntry = {
      id: 'kn_global_1',
      layer: 'global_knowledge',
      scope_id: 'acc_1',
      key: 'policy/hours',
      title: 'Support hours',
      content: 'Mon-Fri 09:00-17:00 ET.',
      status: 'active',
      rev: 1,
      updated_by: 'person:owner',
      updated_at: '2026-12-12T08:00:00Z',
      created_at: '2026-12-12T08:00:00Z',
    };

    renderMemory({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();

        if (url.pathname === '/api/v1/bots/atlas' && method === 'GET') {
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: memoryOn });
        }
        if (url.pathname === '/api/v1/bots/atlas' && method === 'PATCH') {
          const body = (await input.json()) as { memory_on?: boolean };
          memoryOn = Boolean(body.memory_on);
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: memoryOn });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory' && method === 'GET') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file' && method === 'GET') {
          return jsonResponse({
            bot_id: 'atlas',
            path: 'MEMORY.md',
            content: '',
            rev: 0,
            updated_at: '2026-12-12T09:00:00Z',
          });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/journal' && method === 'GET') {
          return jsonResponse({
            items: [
              {
                id: 'jrn_prov_1',
                bot_id: 'atlas',
                path: 'MEMORY.md',
                before: 'Old fact',
                after: 'New fact',
                run_id: 'run_prov_42',
                actor: 'bot:atlas',
                created_at: '2026-12-12T10:15:00Z',
              },
            ],
          });
        }
        if (url.pathname === '/api/v1/knowledge' && method === 'GET') {
          const layer = url.searchParams.get('layer');
          if (layer === 'agent_knowledge') return jsonResponse({ items: [agentEntry] });
          if (layer === 'task_knowledge') return jsonResponse({ items: [taskEntry] });
          if (layer === 'global_knowledge') return jsonResponse({ items: [globalEntry] });
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    // Empty memory state renders when rev === 0 and no files exist.
    expect(await screen.findByTestId('memory-empty-state')).toBeInTheDocument();

    // memory-toggle switches bot memory off and displays saved notice.
    await user.click(screen.getByTestId('memory-toggle'));
    expect(await screen.findByTestId('memory-toggle-notice')).toHaveTextContent(
      'Memory paused for this bot.',
    );
    expect(screen.getByTestId('memory-enabled-pill')).toHaveTextContent('Memory off');

    // Multi-layer knowledge tabs (`memory-layer-tab`).
    expect(await screen.findByText('Concise tone')).toBeInTheDocument();
    const layerTabs = screen.getAllByTestId('memory-layer-tab');
    expect(layerTabs).toHaveLength(3);

    const taskTab = layerTabs.find((el) => el.getAttribute('data-layer') === 'task_knowledge')!;
    await user.click(taskTab);
    expect(await screen.findByText('Incident triage checklist')).toBeInTheDocument();

    const globalTab = layerTabs.find((el) => el.getAttribute('data-layer') === 'global_knowledge')!;
    await user.click(globalTab);
    expect(await screen.findByText('Support hours')).toBeInTheDocument();

    // memory-journal-open shows revision diff + run provenance.
    await user.click(screen.getByTestId('memory-journal-open'));
    const journalPanel = await screen.findByTestId('memory-journal-panel');
    expect(journalPanel).toHaveTextContent('run_prov_42');
    expect(journalPanel).toHaveTextContent('Old fact');
    expect(journalPanel).toHaveTextContent('New fact');
  });

  it('AC3: handles 403 error with retry and offline state cleanly', async () => {
    const user = userEvent.setup();
    let attempts = 0;

    renderMemory({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/bots/atlas') {
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: true });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory') {
          attempts += 1;
          if (attempts === 1) {
            return jsonResponse(
              { title: 'Forbidden', status: 403, code: 'forbidden', detail: 'Memory forbidden' },
              403,
            );
          }
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file') {
          return jsonResponse({
            bot_id: 'atlas',
            path: 'MEMORY.md',
            content: 'Recovered',
            rev: 1,
            updated_at: '2026-12-12T10:00:00Z',
          });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/journal') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/knowledge') {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    const retryBtn = await screen.findByTestId('memory-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);

    expect(await screen.findByTestId('memory-editor')).toHaveValue('Recovered');

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC4: hides write controls for viewer@acme.test and blocks direct global_knowledge edit for member without knowledge:admin', async () => {
    const user = userEvent.setup();
    const baseFetch = async (input: Request): Promise<Response> => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/bots/atlas') {
        return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: true });
      }
      if (url.pathname === '/api/v1/bots/atlas/memory') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/bots/atlas/memory/file') {
        return jsonResponse({
          bot_id: 'atlas',
          path: 'MEMORY.md',
          content: 'Read-only memory',
          rev: 1,
          updated_at: '2026-12-12T10:00:00Z',
        });
      }
      if (url.pathname === '/api/v1/bots/atlas/memory/journal') {
        return jsonResponse({ items: [] });
      }
      if (url.pathname === '/api/v1/knowledge') {
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, 404);
    };

    const { unmount } = renderMemory({
      email: 'viewer@acme.test',
      permissions: VIEWER_PERMISSIONS,
      fetch: baseFetch,
    });

    expect(await screen.findByTestId('memory-editor')).toHaveValue('Read-only memory');
    expect(screen.queryByTestId('memory-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('memory-undo')).not.toBeInTheDocument();
    expect(screen.queryByTestId('memory-toggle')).not.toBeInTheDocument();
    expect(screen.queryByTestId('knowledge-editor-form')).not.toBeInTheDocument();
    unmount();

    // Member with knowledge:write (but no knowledge:admin) can edit agent_knowledge, not global_knowledge.
    renderMemory({
      email: 'member@acme.test',
      permissions: MEMBER_PERMISSIONS,
      fetch: baseFetch,
    });

    expect(await screen.findByTestId('knowledge-editor-form')).toBeInTheDocument();
    const globalTab = screen
      .getAllByTestId('memory-layer-tab')
      .find((el) => el.getAttribute('data-layer') === 'global_knowledge')!;
    await user.click(globalTab);

    expect(await screen.findByTestId('global-knowledge-readonly-notice')).toBeInTheDocument();
    expect(screen.queryByTestId('knowledge-editor-form')).not.toBeInTheDocument();
  });

  it('AC6: renders loading state before memory resolves and forbids users lacking memory/knowledge read permissions', async () => {
    let resolveFiles!: (resp: Response) => void;
    const pending = new Promise<Response>((resolve) => {
      resolveFiles = resolve;
    });

    const { unmount } = renderMemory({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/bots/atlas') {
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: true });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory') {
          return pending;
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file') {
          return jsonResponse({
            bot_id: 'atlas',
            path: 'MEMORY.md',
            content: 'Loaded',
            rev: 1,
            updated_at: '2026-12-12T10:00:00Z',
          });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/journal' || url.pathname === '/api/v1/knowledge') {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    await waitFor(() => {
      expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    });
    resolveFiles(jsonResponse({ items: [] }));
    expect(await screen.findByTestId('memory-editor')).toHaveValue('Loaded');
    unmount();

    renderMemory({
      permissions: ['self:read'],
      fetch: async () => jsonResponse({}, 404),
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
  });

  it('handles uncreated SOUL.md (404 -> empty rev 0 draft), disables journal/undo on shared/MEMORY.md, and preserves task_knowledge scope_id with New entry reset', async () => {
    const user = userEvent.setup();
    const journalPathsRequested: string[] = [];
    const memoryFileQueries: Array<string | null> = [];
    const putKnowledgePayloads: Array<Record<string, unknown>> = [];
    let soulSaved: MemoryFile | null = null;

    const taskEntry: KnowledgeEntry = {
      id: 'kn_task_triage',
      layer: 'task_knowledge',
      scope_id: 'routine:morning-brief',
      key: 'playbook/brief',
      title: 'Morning brief',
      content: 'Summarize overnight alerts.',
      status: 'active',
      rev: 1,
      updated_by: 'person:usr_1',
      updated_at: '2026-12-12T10:35:00Z',
      created_at: '2026-12-12T10:35:00Z',
    };

    renderMemory({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();

        if (url.pathname === '/api/v1/bots/atlas' && method === 'GET') {
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: true });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory' && method === 'GET') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file' && method === 'GET') {
          const requestedPath = url.searchParams.get('path');
          memoryFileQueries.push(requestedPath);
          if (requestedPath === 'SOUL.md') {
            if (soulSaved) return jsonResponse(soulSaved);
            return jsonResponse({ title: 'Not Found', status: 404, code: 'not_found' }, 404);
          }
          return jsonResponse({
            bot_id: 'atlas',
            path: 'MEMORY.md',
            content: 'Bot notes',
            rev: 1,
            updated_at: '2026-12-12T10:00:00Z',
          });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file' && method === 'PUT') {
          const body = (await input.json()) as { path: string; content: string; base_rev: number };
          soulSaved = {
            bot_id: 'atlas',
            path: body.path,
            content: body.content,
            rev: body.base_rev + 1,
            updated_at: '2026-12-12T11:00:00Z',
          };
          return jsonResponse(soulSaved);
        }
        if (url.pathname === '/api/v1/memory/shared' && method === 'GET') {
          return jsonResponse({
            bot_id: 'acc_1',
            path: 'shared/MEMORY.md',
            content: 'Org shared facts',
            rev: 2,
            updated_at: '2026-12-12T09:00:00Z',
          });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/journal' && method === 'GET') {
          journalPathsRequested.push(url.searchParams.get('path') ?? '<none>');
          return jsonResponse({
            items: [
              {
                id: 'jrn_bot_1',
                bot_id: 'atlas',
                path: 'MEMORY.md',
                before: '',
                after: 'Bot notes',
                actor: 'bot:atlas',
                created_at: '2026-12-12T10:00:00Z',
              },
            ],
          });
        }
        if (url.pathname === '/api/v1/knowledge' && method === 'GET') {
          const layer = url.searchParams.get('layer');
          if (layer === 'task_knowledge') return jsonResponse({ items: [taskEntry] });
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/knowledge' && method === 'PUT') {
          const body = (await input.json()) as Record<string, unknown>;
          putKnowledgePayloads.push(body);
          return jsonResponse({
            ...taskEntry,
            id: String(body.entry_id ?? 'kn_task_new'),
            scope_id: String(body.scope_id ?? 'default'),
            key: String(body.key ?? ''),
            title: String(body.title ?? ''),
            content: String(body.content ?? ''),
            rev: Number(body.base_rev ?? 0) + 1,
          });
        }
        return jsonResponse({}, 404);
      },
    });

    // Default MEMORY.md omits ?path= query param.
    expect(await screen.findByTestId('memory-editor')).toHaveValue('Bot notes');
    expect(memoryFileQueries).toContain(null);

    // Uncreated SOUL.md returns 404 -> ready empty draft with rev 0 that can be created.
    await user.click(screen.getByTestId('memory-file-tab-SOUL-md'));
    await waitFor(() => {
      expect(screen.getByTestId('memory-editor')).toHaveValue('');
    });
    expect(document.querySelector('[data-state="error"]')).not.toBeInTheDocument();
    await user.type(screen.getByTestId('memory-editor'), 'Core persona traits');
    await user.click(screen.getByTestId('memory-save'));
    expect(await screen.findByTestId('memory-save-notice')).toHaveTextContent('SOUL.md · rev 1');

    // Switching to shared/MEMORY.md never requests /memory/journal for shared and disables memory-undo.
    const journalCountBeforeShared = journalPathsRequested.length;
    await user.click(screen.getByTestId('memory-file-tab-shared-MEMORY-md'));
    await waitFor(() => {
      expect(screen.getByTestId('memory-editor')).toHaveValue('Org shared facts');
    });
    expect(screen.getByTestId('memory-undo')).toBeDisabled();
    await user.click(screen.getByTestId('memory-journal-open'));
    expect(await screen.findByTestId('memory-journal-shared-notice')).toBeInTheDocument();
    expect(screen.queryByTestId('memory-journal-entry')).not.toBeInTheDocument();
    expect(journalPathsRequested.length).toBe(journalCountBeforeShared);

    // Task knowledge edit preserves original scope_id, and New entry clears selectedKnowledgeId.
    const taskTab = screen
      .getAllByTestId('memory-layer-tab')
      .find((el) => el.getAttribute('data-layer') === 'task_knowledge')!;
    await user.click(taskTab);
    expect(await screen.findByText('Morning brief')).toBeInTheDocument();
    await user.click(screen.getByTestId('knowledge-entry-inspect'));
    expect(screen.getByTestId('knowledge-scope-input')).toHaveValue('routine:morning-brief');

    await user.click(screen.getByTestId('knowledge-save'));
    expect(await screen.findByTestId('knowledge-save-notice')).toHaveTextContent('playbook/brief');
    expect(putKnowledgePayloads[0]).toMatchObject({
      entry_id: 'kn_task_triage',
      layer: 'task_knowledge',
      scope_id: 'routine:morning-brief',
      key: 'playbook/brief',
    });

    // Click New entry -> clears selection so next save creates a brand-new entry with custom scope.
    await user.click(screen.getByTestId('knowledge-new-entry'));
    expect(screen.getByTestId('knowledge-key-input')).toHaveValue('');
    expect(screen.getByTestId('knowledge-scope-input')).toHaveValue('');
    await user.type(screen.getByTestId('knowledge-key-input'), 'playbook/deploy');
    await user.type(screen.getByTestId('knowledge-scope-input'), 'routine:release');
    await user.type(screen.getByTestId('knowledge-content-input'), 'Verify canary health.');
    await user.click(screen.getByTestId('knowledge-save'));

    await waitFor(() => {
      expect(putKnowledgePayloads).toHaveLength(2);
    });
    expect(putKnowledgePayloads[1]?.entry_id).toBeUndefined();
    expect(putKnowledgePayloads[1]).toMatchObject({
      layer: 'task_knowledge',
      scope_id: 'routine:release',
      key: 'playbook/deploy',
      base_rev: 0,
    });
  });

  it('does not fetch secondary memory file before files list succeeds, preventing false 404 errors on uncreated SOUL.md', async () => {
    const user = userEvent.setup();
    let resolveFiles!: (resp: Response) => void;
    const filesPending = new Promise<Response>((resolve) => {
      resolveFiles = resolve;
    });
    const soulRequests: string[] = [];

    renderMemory({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/bots/atlas') {
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: true });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory') {
          return filesPending;
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file') {
          const requestedPath = url.searchParams.get('path');
          if (requestedPath === 'SOUL.md') {
            soulRequests.push(requestedPath);
            return jsonResponse({ title: 'Not Found', status: 404, code: 'not_found' }, 404);
          }
          return jsonResponse({
            bot_id: 'atlas',
            path: 'MEMORY.md',
            content: 'Ready',
            rev: 1,
            updated_at: '2026-12-12T10:00:00Z',
          });
        }
        if (
          url.pathname === '/api/v1/bots/atlas/memory/journal' ||
          url.pathname === '/api/v1/knowledge'
        ) {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    await waitFor(() => {
      expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    });
    expect(soulRequests).toHaveLength(0);

    resolveFiles(jsonResponse({ items: [] }));
    expect(await screen.findByTestId('memory-editor')).toHaveValue('Ready');

    await user.click(screen.getByTestId('memory-file-tab-SOUL-md'));
    await waitFor(() => {
      expect(soulRequests).toEqual(['SOUL.md']);
      expect(screen.getByTestId('memory-editor')).toHaveValue('');
    });
    expect(document.querySelector('[data-state="error"]')).not.toBeInTheDocument();
  });

  it('memory-retry does not bypass fileQueryEnabled on SOUL.md when filesQuery is errored, recovering cleanly once filesQuery succeeds', async () => {
    const user = userEvent.setup();
    let filesCalls = 0;
    let resolveThirdFiles!: (resp: Response) => void;
    const thirdFilesPending = new Promise<Response>((resolve) => {
      resolveThirdFiles = resolve;
    });
    let trackingScreenRetry = false;
    let soulCallsAfterScreenRetry = 0;

    renderMemory({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();
        if (url.pathname === '/api/v1/bots/atlas') {
          return jsonResponse({ id: 'atlas', name: 'Atlas', memory_on: true });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory' && method === 'GET') {
          filesCalls += 1;
          if (filesCalls === 2) {
            return jsonResponse(
              { title: 'Unavailable', status: 503, code: 'unavailable', detail: 'Temporary blip' },
              503,
            );
          }
          if (filesCalls === 3) {
            return thirdFilesPending;
          }
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file' && method === 'GET') {
          const requestedPath = url.searchParams.get('path');
          if (requestedPath === 'SOUL.md') {
            if (trackingScreenRetry) {
              soulCallsAfterScreenRetry += 1;
            }
            return jsonResponse({ title: 'Not Found', status: 404, code: 'not_found' }, 404);
          }
          return jsonResponse({
            bot_id: 'atlas',
            path: 'MEMORY.md',
            content: 'Ready',
            rev: 1,
            updated_at: '2026-12-12T10:00:00Z',
          });
        }
        if (url.pathname === '/api/v1/bots/atlas/memory/file' && method === 'PUT') {
          return jsonResponse(
            { title: 'Error', status: 500, code: 'internal', detail: 'Save failed' },
            500,
          );
        }
        if (
          url.pathname === '/api/v1/bots/atlas/memory/journal' ||
          url.pathname === '/api/v1/knowledge'
        ) {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByTestId('memory-editor')).toHaveValue('Ready');

    // Switch to uncreated SOUL.md (404 -> empty rev 0 draft).
    await user.click(screen.getByTestId('memory-file-tab-SOUL-md'));
    await waitFor(() => {
      expect(screen.getByTestId('memory-editor')).toHaveValue('');
    });

    // Trigger action error, then click memory-error-retry while GET /memory fails (putting filesQuery into error -> fileQueryEnabled=false).
    await user.click(screen.getByTestId('memory-save'));
    await user.click(await screen.findByTestId('memory-error-retry'));
    const screenRetry = await screen.findByTestId('memory-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();

    // Clicking memory-retry must NOT fire SOUL.md while filesQuery is still pending/not-succeeded.
    trackingScreenRetry = true;
    await user.click(screenRetry);
    await waitFor(() => {
      expect(filesCalls).toBe(3);
    });
    expect(soulCallsAfterScreenRetry).toBe(0);

    // Once filesQuery succeeds, fileQueryEnabled flips back to true and SOUL.md recovers cleanly to ready without a false 404 error.
    resolveThirdFiles(jsonResponse({ items: [] }));
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).not.toBeInTheDocument();
      expect(screen.getByTestId('memory-editor')).toHaveValue('');
    });
  });
});
