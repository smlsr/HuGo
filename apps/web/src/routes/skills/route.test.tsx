// Tests for WEB-SKILLS (S12: Skills + CR-003 Multi-File Skill Bundles)
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import { SkillsRoute } from './route';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json' },
  });
}

const OWNER_PERMS = [
  { obj: 'bot', act: 'read' },
  { obj: 'skill', act: 'read' },
  { obj: 'skill', act: 'write' },
  { obj: 'skill', act: 'admin' },
];

const MEMBER_PERMS = [
  { obj: 'bot', act: 'read' },
  { obj: 'skill', act: 'read' },
  { obj: 'skill', act: 'write' },
];

const VIEWER_PERMS = [
  { obj: 'bot', act: 'read' },
  { obj: 'skill', act: 'read' },
];

function renderSkills(
  fetchImpl: typeof fetch,
  permissions: Array<{ obj: string; act: string }> = OWNER_PERMS,
) {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });

  const { client, tokenStore } = createHugoApiClient({
    baseUrl: 'https://hugo.localtest.me',
    fetch: fetchImpl,
    allowCookieRefresh: false,
  });

  const authController = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        accountId: 'acc_acme',
      },
      permissions: toPermissionSet(permissions),
      permissionsLoaded: true,
    },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={authController}>
          <SkillsRoute />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const SCRIPT_SHA = 'a'.repeat(64);

describe('WEB-SKILLS S12 Skills', () => {
  it('AC1: exercises skill-new, skill-save (revision listed), skill-rollback, and skill-import (preview then added)', async () => {
    const user = userEvent.setup();
    const idempotencyKeys: string[] = [];

    const bots = [
      { id: 'bot_atlas', name: 'atlas' },
      { id: 'bot_scout', name: 'scout' },
    ];
    const skills: Array<Record<string, unknown>> = [
      {
        id: 'skl_leads',
        bot_id: 'bot_atlas',
        name: 'export-leads',
        description: 'Export CRM leads.',
        source: 'taught',
        revision: 2,
        digest: '1111111111111111',
        enabled: true,
      },
    ];
    const revisionsBySkill: Record<string, Array<Record<string, unknown>>> = {
      skl_leads: [
        { id: 'rev_2', skill_id: 'skl_leads', revision: 2, digest: '1111111111111111', author: 'owner@acme.test' },
        { id: 'rev_1', skill_id: 'skl_leads', revision: 1, digest: '0000000000000000', author: 'owner@acme.test' },
      ],
    };

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();
      const idem = req.headers.get('Idempotency-Key');
      if (idem) idempotencyKeys.push(idem);

      if (url.pathname === '/api/v1/bots' && method === 'GET') {
        return jsonResponse({ items: bots });
      }
      if (url.pathname === '/api/v1/skills' && method === 'GET') {
        return jsonResponse({ items: skills });
      }
      if (url.pathname === '/api/v1/skills' && method === 'POST') {
        const created = {
          id: 'skl_new_1',
          bot_id: 'bot_atlas',
          name: 'weekly-summary',
          description: 'Summarize weekly pipeline metrics.',
          source: 'authored',
          revision: 1,
          digest: '2222222222222222',
          enabled: true,
        };
        skills.push(created);
        revisionsBySkill.skl_new_1 = [
          { id: 'rev_new_1', skill_id: 'skl_new_1', revision: 1, digest: '2222222222222222' },
        ];
        return jsonResponse(created, 200);
      }
      if (url.pathname === '/api/v1/skills/import' && method === 'POST') {
        const body = (await req.json()) as { preview?: boolean };
        if (body.preview) {
          return jsonResponse({
            preview: true,
            owner: 'acme',
            repo: 'hugo-skills',
            folder_path: 'skills/triage',
            commit_sha: 'deadbeef1234',
            scripts_unapproved: true,
            imported: [{ name: 'triage-inbox', description: 'Imported triage skill.' }],
          });
        }
        const importedSkill = {
          id: 'skl_imp_1',
          bot_id: 'bot_atlas',
          name: 'triage-inbox',
          description: 'Imported triage skill.',
          source: 'authored',
          revision: 1,
          digest: '3333333333333333',
          enabled: true,
        };
        skills.push(importedSkill);
        revisionsBySkill.skl_imp_1 = [
          { id: 'rev_imp_1', skill_id: 'skl_imp_1', revision: 1, digest: '3333333333333333' },
        ];
        return jsonResponse({
          id: 'skl_imp_1',
          name: 'triage-inbox',
          scripts_unapproved: true,
          imported: [importedSkill],
        });
      }
      if (url.pathname.match(/^\/api\/v1\/skills\/[^/]+$/) && method === 'GET') {
        const id = url.pathname.split('/').pop()!;
        const found = skills.find((s) => s.id === id);
        return found ? jsonResponse(found) : jsonResponse({}, 404);
      }
      if (url.pathname.match(/^\/api\/v1\/skills\/[^/]+\/revisions$/) && method === 'GET') {
        const id = url.pathname.split('/')[4]!;
        return jsonResponse({ items: revisionsBySkill[id] ?? [] });
      }
      if (url.pathname.match(/^\/api\/v1\/skills\/[^/]+\/rollback$/) && method === 'POST') {
        const id = url.pathname.split('/')[4]!;
        const idx = skills.findIndex((s) => s.id === id);
        if (idx >= 0) {
          skills[idx] = { ...skills[idx], revision: 3, digest: '0000000000000000' };
          revisionsBySkill[id] = [
            { id: 'rev_3', skill_id: id, revision: 3, digest: '0000000000000000' },
            ...(revisionsBySkill[id] ?? []),
          ];
          return jsonResponse(skills[idx]);
        }
        return jsonResponse({}, 404);
      }
      if (url.pathname.match(/^\/api\/v1\/skills\/[^/]+\/files$/) && method === 'GET') {
        return jsonResponse({
          items: [{ path: 'SKILL.md', size_bytes: 120, sha256: 'b'.repeat(64) }],
        });
      }
      if (url.pathname.match(/^\/api\/v1\/skills\/[^/]+\/files\/content$/) && method === 'GET') {
        return jsonResponse({ path: 'SKILL.md', encoding: 'utf8', content: '# Skill' });
      }
      return jsonResponse({}, 404);
    });

    renderSkills(fetchMock as unknown as typeof fetch);

    expect(await screen.findByTestId('screen-skills')).toBeInTheDocument();
    const list = await screen.findByTestId('skills-list');
    expect(within(list).getByText('export-leads')).toBeInTheDocument();

    // 1. skill-rollback on export-leads (rev 2 -> rev 1 becomes active rev 3)
    await user.click(await screen.findByTestId('skill-rollback'));
    expect(await screen.findByText(/Rolled back "export-leads" to revision 1/)).toBeInTheDocument();

    // 2. skill-new + skill-save -> new revision listed
    await user.click(screen.getByTestId('skill-new'));
    expect(screen.getByTestId('skill-editor')).toBeInTheDocument();
    await user.click(screen.getByTestId('skill-save'));
    expect(await within(screen.getByTestId('skills-list')).findByText('weekly-summary')).toBeInTheDocument();

    // 3. skill-import -> preview shown, then confirmed and added to list
    await user.click(screen.getByTestId('skill-import'));
    await user.click(screen.getByTestId('skill-import-preview-btn'));
    expect(await screen.findByTestId('skill-import-preview')).toHaveTextContent(
      'Scripts unapproved (consent required)',
    );
    await user.click(screen.getByTestId('skill-import-confirm'));
    expect(await within(screen.getByTestId('skills-list')).findByText('triage-inbox')).toBeInTheDocument();

    expect(idempotencyKeys.length).toBeGreaterThanOrEqual(4);
  });

  it('AC4 & AC6: manages CR-003 multi-file bundle (skill-file-add, skill-file-delete, skill-script-approve, skill-bot-attach)', async () => {
    const user = userEvent.setup();
    let revision = 1;
    let files: Array<Record<string, unknown>> = [
      { path: 'SKILL.md', size_bytes: 90, sha256: 'b'.repeat(64), revision: 1 },
    ];
    const contents: Record<string, string> = {
      'SKILL.md': '# Export Leads',
    };
    const attachedBots = new Set<string>();

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({
          items: [
            { id: 'bot_atlas', name: 'atlas' },
            { id: 'bot_scout', name: 'scout' },
          ],
        });
      }
      if (url.pathname === '/api/v1/skills' && method === 'GET') {
        const botFilter = url.searchParams.get('bot_id');
        const skillRecord = {
          id: 'skl_bundle',
          bot_id: 'bot_atlas',
          name: 'crm-bundle',
          description: 'Multi-file CRM skill.',
          source: 'authored',
          revision,
          digest: 'c'.repeat(64),
          enabled: true,
        };
        if (botFilter) {
          const visible = botFilter === 'bot_atlas' || attachedBots.has(botFilter);
          return jsonResponse({ items: visible ? [skillRecord] : [] });
        }
        return jsonResponse({ items: [skillRecord] });
      }
      if (url.pathname === '/api/v1/skills/skl_bundle' && method === 'GET') {
        return jsonResponse({
          id: 'skl_bundle',
          bot_id: 'bot_atlas',
          name: 'crm-bundle',
          description: 'Multi-file CRM skill.',
          source: 'authored',
          revision,
          digest: 'c'.repeat(64),
          enabled: true,
        });
      }
      if (url.pathname === '/api/v1/skills/skl_bundle/revisions' && method === 'GET') {
        return jsonResponse({
          items: [{ id: `rev_${revision}`, skill_id: 'skl_bundle', revision, digest: 'c'.repeat(64) }],
        });
      }
      if (url.pathname === '/api/v1/skills/skl_bundle/files' && method === 'GET') {
        return jsonResponse({ items: files });
      }
      if (url.pathname === '/api/v1/skills/skl_bundle/files/content' && method === 'GET') {
        const p = url.searchParams.get('path') ?? 'SKILL.md';
        return jsonResponse({ path: p, encoding: 'utf8', content: contents[p] ?? '' });
      }
      if (url.pathname === '/api/v1/skills/skl_bundle/files/content' && method === 'PUT') {
        const body = (await req.json()) as { path: string; content: string };
        revision += 1;
        contents[body.path] = body.content;
        const entry = {
          path: body.path,
          size_bytes: body.content.length,
          sha256: SCRIPT_SHA,
          executable: body.path.startsWith('scripts/'),
          revision,
          approval: { approved: false },
        };
        files = [...files.filter((f) => f.path !== body.path), entry];
        return jsonResponse({ file: entry, revision, bundle_digest: 'd'.repeat(64) });
      }
      if (url.pathname === '/api/v1/skills/skl_bundle/files/content' && method === 'DELETE') {
        const p = url.searchParams.get('path') ?? '';
        revision += 1;
        files = files.filter((f) => f.path !== p);
        return jsonResponse({ deleted_path: p, revision, bundle_digest: 'e'.repeat(64) });
      }
      if (url.pathname === '/api/v1/skills/skl_bundle/scripts/approvals' && method === 'POST') {
        const body = (await req.json()) as { script_path: string; script_sha256: string; runtime: string };
        files = files.map((f) =>
          f.path === body.script_path
            ? {
                ...f,
                approval: {
                  approved: true,
                  approval_id: 'apr_script_1',
                  runtime: body.runtime,
                },
              }
            : f,
        );
        return jsonResponse({
          id: 'apr_script_1',
          skill_id: 'skl_bundle',
          script_path: body.script_path,
          script_sha256: body.script_sha256,
          runtime: body.runtime,
        });
      }
      if (url.pathname === '/api/v1/bots/bot_scout/skills/skl_bundle' && method === 'PUT') {
        attachedBots.add('bot_scout');
        return jsonResponse({ bot_id: 'bot_scout', skill_id: 'skl_bundle', attached: true });
      }
      if (url.pathname === '/api/v1/bots/bot_scout/skills/skl_bundle' && method === 'DELETE') {
        attachedBots.delete('bot_scout');
        return new Response(null, { status: 204 });
      }
      return jsonResponse({}, 404);
    });

    renderSkills(fetchMock as unknown as typeof fetch, OWNER_PERMS);

    expect(await screen.findByTestId('skill-file-tree')).toBeInTheDocument();

    // 1. Add scripts/summarize.py via skill-file-add
    await user.click(screen.getByTestId('skill-file-add'));
    expect(await within(screen.getByTestId('skill-file-tree')).findByText('scripts/summarize.py')).toBeInTheDocument();
    expect(screen.getByText('Approval required')).toBeInTheDocument();

    // 2. Approve script digest via skill-script-approve (requires skill:admin)
    await user.click(screen.getByTestId('skill-script-approve'));
    expect(await screen.findByText(/Digest approved/)).toBeInTheDocument();

    // 3. Attach skill to second bot (scout) via skill-bot-attach
    await user.selectOptions(screen.getByTestId('skill-bot-select'), 'bot_scout');
    await user.click(screen.getByTestId('skill-bot-attach'));
    expect(await screen.findByText(/Attached "crm-bundle" to bot scout/)).toBeInTheDocument();

    // 4. Delete scripts/summarize.py via skill-file-delete
    await user.click(screen.getByTestId('skill-file-delete'));
    await waitFor(() => {
      expect(within(screen.getByTestId('skill-file-tree')).queryByText('scripts/summarize.py')).not.toBeInTheDocument();
    });
  });

  it('AC2: hides skill:write controls for viewer and hides skill:admin script approval for member', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') {
        return jsonResponse({ items: [{ id: 'bot_atlas', name: 'atlas' }] });
      }
      if (url.pathname === '/api/v1/skills') {
        return jsonResponse({
          items: [{ id: 'skl_1', bot_id: 'bot_atlas', name: 'export-leads', revision: 1, enabled: true }],
        });
      }
      if (url.pathname === '/api/v1/skills/skl_1') {
        return jsonResponse({ id: 'skl_1', bot_id: 'bot_atlas', name: 'export-leads', revision: 1, enabled: true });
      }
      if (url.pathname === '/api/v1/skills/skl_1/revisions') {
        return jsonResponse({ items: [{ id: 'r1', revision: 1 }] });
      }
      if (url.pathname === '/api/v1/skills/skl_1/files') {
        return jsonResponse({
          items: [
            { path: 'SKILL.md', size_bytes: 50, sha256: 'b'.repeat(64) },
            { path: 'scripts/run.py', size_bytes: 30, sha256: SCRIPT_SHA, approval: { approved: false } },
          ],
        });
      }
      if (url.pathname === '/api/v1/skills/skl_1/files/content') {
        return jsonResponse({ path: 'SKILL.md', encoding: 'utf8', content: '# Export' });
      }
      return jsonResponse({}, 404);
    });

    // Viewer: no write or admin clickables
    renderSkills(fetchMock as unknown as typeof fetch, VIEWER_PERMS);
    expect(await screen.findByTestId('skill-file-tree')).toBeInTheDocument();
    expect(screen.queryByTestId('skill-new')).not.toBeInTheDocument();
    expect(screen.queryByTestId('skill-import')).not.toBeInTheDocument();
    expect(screen.queryByTestId('skill-file-add')).not.toBeInTheDocument();
    expect(screen.queryByTestId('skill-script-approve')).not.toBeInTheDocument();
    expect(screen.queryByTestId('skill-bot-attach')).not.toBeInTheDocument();
    cleanup();

    // Member (skill:write without skill:admin): sees skill-new & skill-file-add, NOT skill-script-approve
    renderSkills(fetchMock as unknown as typeof fetch, MEMBER_PERMS);
    expect(await screen.findByTestId('skill-file-tree')).toBeInTheDocument();
    expect(screen.getByTestId('skill-new')).toBeInTheDocument();
    expect(screen.getByTestId('skill-file-add')).toBeInTheDocument();
    expect(screen.queryByTestId('skill-script-approve')).not.toBeInTheDocument();
  });

  it('AC3: renders empty, 403 error with Retry, and 503 offline states cleanly', async () => {
    const emptyFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: [] });
      if (url.pathname === '/api/v1/skills') return jsonResponse({ items: [] });
      return jsonResponse({}, 404);
    });
    const emptyView = renderSkills(emptyFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(emptyView.container.querySelector('[data-state="empty"]')).not.toBeNull();
    });
    cleanup();

    let attempts = 0;
    const errorFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: [] });
      if (url.pathname === '/api/v1/skills') {
        attempts += 1;
        return jsonResponse({ detail: 'Forbidden: skill:read required.' }, 403);
      }
      return jsonResponse({}, 404);
    });
    const user = userEvent.setup();
    const errView = renderSkills(errorFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(errView.container.querySelector('[data-state="error"]')).not.toBeNull();
    });
    await user.click(screen.getByTestId('skills-retry'));
    await waitFor(() => expect(attempts).toBeGreaterThanOrEqual(2));
    cleanup();

    const offlineFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      if (url.pathname === '/api/v1/bots') return jsonResponse({ items: [] });
      if (url.pathname === '/api/v1/skills') {
        return jsonResponse({ code: 'bot_offline', detail: 'Offline.' }, 503);
      }
      return jsonResponse({}, 404);
    });
    const offlineView = renderSkills(offlineFetch as unknown as typeof fetch);
    await waitFor(() => {
      expect(offlineView.container.querySelector('[data-state="offline"]')).not.toBeNull();
    });
  });

  it('Bugbot R1 #1-#4: preserves bundle via PutSkillFile, hydrates bot attachments & protects owner bot, guards binary/error files, and clears stale import preview', async () => {
    const user = userEvent.setup();
    let putWholeSkillCalled = false;
    const putFilePayloads: Array<Record<string, unknown>> = [];
    const attachedBots = new Set<string>(['bot_scout']);

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(req.url, 'https://hugo.localtest.me');
      const method = req.method.toUpperCase();

      if (url.pathname === '/api/v1/bots' && method === 'GET') {
        return jsonResponse({
          items: [
            { id: 'bot_atlas', name: 'atlas' },
            { id: 'bot_scout', name: 'scout' },
          ],
        });
      }
      if (url.pathname === '/api/v1/skills' && method === 'GET') {
        const botId = url.searchParams.get('bot_id');
        const skill = {
          id: 'skl_multi',
          bot_id: 'bot_atlas',
          name: 'multi-bundle',
          description: 'Bundle with scripts and binary asset.',
          source: 'authored',
          revision: 2,
          digest: 'a'.repeat(64),
          enabled: true,
        };
        if (botId) {
          const attached = botId === 'bot_atlas' || attachedBots.has(botId);
          return jsonResponse({ items: attached ? [skill] : [] });
        }
        return jsonResponse({ items: [skill] });
      }
      if (url.pathname === '/api/v1/skills/skl_multi' && method === 'GET') {
        return jsonResponse({
          id: 'skl_multi',
          bot_id: 'bot_atlas',
          name: 'multi-bundle',
          description: 'Bundle with scripts and binary asset.',
          source: 'authored',
          revision: 2,
          digest: 'a'.repeat(64),
          enabled: true,
        });
      }
      if (url.pathname === '/api/v1/skills/skl_multi' && method === 'PUT') {
        putWholeSkillCalled = true;
        return jsonResponse({}, 500);
      }
      if (url.pathname === '/api/v1/skills/skl_multi/revisions' && method === 'GET') {
        return jsonResponse({ items: [{ id: 'rev_2', revision: 2 }] });
      }
      if (url.pathname === '/api/v1/skills/skl_multi/files' && method === 'GET') {
        return jsonResponse({
          items: [
            { path: 'SKILL.md', size_bytes: 60, sha256: 'b'.repeat(64) },
            { path: 'scripts/run.py', size_bytes: 30, sha256: SCRIPT_SHA },
            { path: 'assets/logo.png', size_bytes: 120, sha256: 'c'.repeat(64) },
            { path: 'references/broken.md', size_bytes: 10, sha256: 'd'.repeat(64) },
          ],
        });
      }
      if (url.pathname === '/api/v1/skills/skl_multi/files/content' && method === 'GET') {
        const p = url.searchParams.get('path') ?? 'SKILL.md';
        if (p === 'SKILL.md') {
          return jsonResponse({ path: 'SKILL.md', encoding: 'utf8', content: '# Real SKILL.md body' });
        }
        if (p === 'scripts/run.py') {
          return jsonResponse({ path: 'scripts/run.py', encoding: 'utf8', content: 'print("hi")' });
        }
        if (p === 'assets/logo.png') {
          return jsonResponse({ path: 'assets/logo.png', encoding: 'base64', content: 'iVBORw0KGgo=' });
        }
        return jsonResponse({ detail: 'Disk read failure' }, 500);
      }
      if (url.pathname === '/api/v1/skills/skl_multi/files/content' && method === 'PUT') {
        const body = (await req.json()) as Record<string, unknown>;
        putFilePayloads.push(body);
        return jsonResponse({
          skill: { id: 'skl_multi', name: 'multi-bundle', revision: 3 },
          file: { path: body.path, sha256: 'e'.repeat(64) },
          revision: 3,
          bundle_digest: 'f'.repeat(64),
        });
      }
      if (url.pathname === '/api/v1/bots/bot_scout/skills/skl_multi' && method === 'DELETE') {
        attachedBots.delete('bot_scout');
        return new Response(null, { status: 204 });
      }
      if (url.pathname === '/api/v1/skills/import' && method === 'POST') {
        return jsonResponse({
          preview: true,
          owner: 'acme',
          repo: 'hugo-skills',
          commit_sha: 'abc123',
          scripts_unapproved: false,
          imported: [{ name: 'triage' }],
        });
      }
      return jsonResponse({}, 404);
    });

    renderSkills(fetchMock as unknown as typeof fetch, OWNER_PERMS);
    expect(await screen.findByTestId('skill-file-tree')).toBeInTheDocument();

    // #1: Select scripts/run.py first, then click Edit SKILL.md -> fetches SKILL.md and saves via PutSkillFile
    await user.click(screen.getByText('scripts/run.py'));
    await waitFor(() => {
      expect(screen.getByTestId('skill-file-content-textarea')).toHaveValue('print("hi")');
    });
    await user.click(screen.getByTestId('skill-edit-btn'));
    await waitFor(() => {
      expect(screen.getByTestId('skill-md-input')).toHaveValue('# Real SKILL.md body');
    });
    await user.click(screen.getByTestId('skill-save'));
    await waitFor(() => {
      expect(putFilePayloads).toHaveLength(1);
    });
    expect(putWholeSkillCalled).toBe(false);
    expect(putFilePayloads[0]).toMatchObject({
      path: 'SKILL.md',
      content: '# Real SKILL.md body',
      encoding: 'utf8',
      base_revision: 2,
    });

    // #2: Non-owner attached bot (scout) starts as Attached -> Detach works; owner bot (atlas) shows Owner bot & disables button
    expect(await screen.findByTestId('skill-bot-attach')).toHaveTextContent('Detach from bot');
    await user.click(screen.getByTestId('skill-bot-attach'));
    expect(await screen.findByText(/Detached "multi-bundle" from bot scout/)).toBeInTheDocument();

    await user.selectOptions(screen.getByTestId('skill-bot-select'), 'bot_atlas');
    expect(screen.getByTestId('skill-bot-attach')).toBeDisabled();
    expect(screen.getByTestId('skill-bot-attach')).toHaveTextContent('Owner bot');

    // #3: Binary base64 file disables inline save; error file shows error state and disables inline save
    await user.click(screen.getByText('assets/logo.png'));
    expect(await screen.findByTestId('skill-file-binary-notice')).toBeInTheDocument();
    expect(screen.getByTestId('skill-file-save-inline')).toBeDisabled();

    await user.click(screen.getByText('references/broken.md'));
    expect(await screen.findByText(/Disk read failure/)).toBeInTheDocument();
    expect(screen.getByTestId('skill-file-save-inline')).toBeDisabled();

    // #4: Changing import URL or subpath invalidates stale import preview
    await user.click(screen.getByTestId('skill-import'));
    await user.click(screen.getByTestId('skill-import-preview-btn'));
    expect(await screen.findByTestId('skill-import-preview')).toBeInTheDocument();
    expect(screen.getByTestId('skill-import-confirm')).toBeInTheDocument();

    await user.type(screen.getByTestId('skill-import-url'), '/other');
    expect(screen.queryByTestId('skill-import-preview')).not.toBeInTheDocument();
    expect(screen.queryByTestId('skill-import-confirm')).not.toBeInTheDocument();

    await user.click(screen.getByTestId('skill-import-preview-btn'));
    expect(await screen.findByTestId('skill-import-preview')).toBeInTheDocument();
    await user.type(screen.getByTestId('skill-import-subpath'), '/nested');
    expect(screen.queryByTestId('skill-import-preview')).not.toBeInTheDocument();
  });
});
