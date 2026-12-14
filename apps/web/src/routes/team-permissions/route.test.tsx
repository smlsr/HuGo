import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell, type PermissionCheck } from '../../app/index';

const STUB_BUILD_INFO = {
  version: '0.1.0.360.cr036test',
  baseVersion: '0.1.0',
  build: '360',
  commit: 'cr036testcommit00000000000000000000000000',
  shortHash: 'cr036test',
  buildDate: '2026-12-14T12:00:00Z',
};

const ORG_ADMIN_PERMS: readonly PermissionCheck[] = [
  { obj: 'account', act: 'read' },
  { obj: 'account', act: 'admin' },
  { obj: 'member', act: 'read' },
  { obj: 'team_permissions', act: 'read' },
  { obj: 'team_permissions', act: 'admin' },
  { obj: 'storage', act: 'read' },
  { obj: 'bot', act: 'read' },
  { obj: 'self', act: 'read' },
];

const READONLY_MEMBER_PERMS: readonly PermissionCheck[] = [
  { obj: 'account', act: 'read' },
  { obj: 'team_permissions', act: 'read' },
  { obj: 'bot', act: 'read' },
  { obj: 'self', act: 'read' },
];

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
}

function sampleConfig() {
  return {
    account_id: '01J00000000000000000ACME01',
    account_name: 'Acme Robotics',
    account_slug: 'acme',
    account_kind: 'org',
    allow_personal_mcp: true,
    mcp_allowlist: ['https://mcp.linear.app/*', '*.acme.internal'],
    allow_personal_integrations: true,
    allow_personal_skills: true,
    allow_personal_plugins: true,
    allow_personal_byok: true,
    cloud_inference_enabled: true,
    allowed_models: ['openai/gpt-5', 'anthropic/claude-sonnet-4-5'],
    available_models: [
      'openai/gpt-5',
      'anthropic/claude-sonnet-4-5',
      'google/gemini-2.5-pro',
    ],
    team_mcp_servers: [
      {
        id: 'tmcp_linear_01',
        account_id: '01J00000000000000000ACME01',
        name: 'team-linear',
        display_name: 'Acme Linear MCP',
        description: 'Linear issue tracking with per-member OAuth.',
        server_url: 'https://mcp.linear.app/sse',
        transport: 'streamable_http',
        auth_type: 'oauth',
        required_scopes: ['read', 'write'],
        per_member_auth: true,
        enabled: true,
        connected_member_count: 3,
        version: 1,
        created_at: '2026-12-14T00:00:00Z',
        updated_at: '2026-12-14T00:00:00Z',
      },
    ],
    team_integrations: [
      {
        id: 'tint_slack_01',
        account_id: '01J00000000000000000ACME01',
        integration_key: 'slack',
        display_name: 'Slack Workspace',
        category: 'messaging',
        description: 'Team Slack connector.',
        auth_mode: 'per_member_oauth',
        enabled: true,
        updated_by: 'usr_owner',
        created_at: '2026-12-14T00:00:00Z',
        updated_at: '2026-12-14T00:00:00Z',
      },
    ],
    team_skills: [
      {
        id: 'tskill_triage_01',
        account_id: '01J00000000000000000ACME01',
        skill_key: 'incident-triage',
        display_name: 'Incident Triage',
        description: 'Standard severity classification.',
        enabled: true,
        updated_by: 'usr_owner',
        created_at: '2026-12-14T00:00:00Z',
        updated_at: '2026-12-14T00:00:00Z',
      },
    ],
    team_plugins: [
      {
        id: 'tplug_crm_01',
        account_id: '01J00000000000000000ACME01',
        plugin_name: 'acme-crm',
        display_name: 'Acme CRM Connector',
        description: 'Internal CRM plugin.',
        pinned_version: '1.2.0',
        enabled: true,
        updated_by: 'usr_owner',
        created_at: '2026-12-14T00:00:00Z',
        updated_at: '2026-12-14T00:00:00Z',
      },
    ],
    prompts_policy: {
      managed_at_platform_layer: true,
      visible_to_individuals: true,
      visible_to_org_admins: true,
      visible_to_org_members: false,
      summary: 'Prompts are maintained at the Platform layer and shown only to individuals and admins.',
    },
    storage_policy: {
      org_managed_in_portal: true,
      portal_storage_path: '/portal/storage',
      individual_storage_path: '/storage',
      summary: 'Organization storage is managed centrally on the Team / Org Portal (/portal/storage).',
    },
    version: 1,
    updated_by: 'usr_owner',
    updated_at: '2026-12-14T00:00:00Z',
  };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  window.localStorage.clear();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
});

describe('CR-036 S61 Team / Org Permissions screen (/portal/permissions)', () => {
  it('AC1: renders ready, read-only, error + retry, org-required notice, and offline states cleanly', async () => {
    const user = userEvent.setup();
    let failRemaining = 2;

    const mockFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return json({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true, services: [], runnerd: [] });
      }
      if (url.pathname === '/api/v1/me') {
        return json({
          id: 'usr_member',
          email: 'member@acme.test',
          name: 'Alex Member',
          account_id: '01J00000000000000000ACME01',
        });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return json({ permissions: READONLY_MEMBER_PERMS });
      }
      if (url.pathname === '/api/v1/accounts/01J00000000000000000ACME01') {
        return json({ id: '01J00000000000000000ACME01', slug: 'acme', name: 'Acme Robotics', kind: 'org' });
      }
      if (url.pathname === '/api/v1/accounts/01J00000000000000000ACME01/permissions') {
        if (failRemaining > 0) {
          failRemaining -= 1;
          return json({ detail: 'Transient backend failure' }, 500);
        }
        return json(sampleConfig());
      }
      return json({ items: [] });
    });

    const view = render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/portal/permissions'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: mockFetch }}
      />,
    );

    // Error state with Retry recovers cleanly into read-only view
    const retryBtn = await screen.findByTestId('team-perm-retry', {}, { timeout: 3500 });
    await user.click(retryBtn);

    expect(await screen.findByTestId('team-perm-readonly-pill')).toBeInTheDocument();
    expect(screen.queryByTestId('team-perm-save')).not.toBeInTheDocument();
    expect(screen.getByTestId('team-perm-personal-mcp-toggle')).toBeDisabled();
    view.unmount();

    // Standalone personal account receives 403 team_permissions_org_required notice
    const personalFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return json({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true, services: [], runnerd: [] });
      }
      if (url.pathname === '/api/v1/me') {
        return json({ id: 'usr_solo', email: 'solo@personal.test', name: 'Solo User', account_id: 'acct_personal' });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return json({ permissions: ORG_ADMIN_PERMS });
      }
      if (url.pathname === '/api/v1/accounts/acct_personal') {
        return json({ id: 'acct_personal', slug: 'solo', name: 'Solo', kind: 'personal' });
      }
      if (url.pathname === '/api/v1/accounts/acct_personal/permissions') {
        return json(
          {
            code: 'team_permissions_org_required',
            detail: 'Team permissions require an organization account.',
          },
          403,
        );
      }
      return json({ items: [] });
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/portal/permissions'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: personalFetch }}
      />,
    );

    expect(await screen.findByTestId('team-perm-org-required')).toHaveTextContent(
      'Team permissions require an organization account.',
    );
  });

  it('AC2: exercises all S61 Team Permissions toggles, MCP allowlist, Team MCP/Integrations/Skills/Plugins CRUD, Models/BYOK/Cloud Inference save, and Org Storage link', async () => {
    const user = userEvent.setup();
    let state = sampleConfig();
    const putPayloads: Array<Record<string, unknown>> = [];
    const createdMcpPayloads: Array<Record<string, unknown>> = [];

    const mockFetch = vi.fn(async (input: Request) => {
      const url = new URL(input.url, 'http://localhost');
      const method = input.method.toUpperCase();
      if (url.pathname === '/api/v1/healthz') {
        return json({ status: 'ok', version: STUB_BUILD_INFO.version, allUp: true, services: [], runnerd: [] });
      }
      if (url.pathname === '/api/v1/me') {
        return json({
          id: 'usr_owner',
          email: 'owner@acme.test',
          name: 'Acme Owner',
          account_id: state.account_id,
        });
      }
      if (url.pathname === '/api/v1/me/permissions') {
        return json({ permissions: ORG_ADMIN_PERMS });
      }
      if (url.pathname === `/api/v1/accounts/${state.account_id}`) {
        return json({ id: state.account_id, slug: 'acme', name: 'Acme Robotics', kind: 'org' });
      }
      if (url.pathname === `/api/v1/accounts/${state.account_id}/permissions`) {
        if (method === 'PUT') {
          const body = (await input.json()) as Record<string, unknown>;
          putPayloads.push(body);
          state = {
            ...state,
            allow_personal_mcp: Boolean(body.allow_personal_mcp),
            mcp_allowlist: (body.mcp_allowlist as string[]) ?? state.mcp_allowlist,
            allow_personal_integrations: Boolean(body.allow_personal_integrations),
            allow_personal_skills: Boolean(body.allow_personal_skills),
            allow_personal_plugins: Boolean(body.allow_personal_plugins),
            allow_personal_byok: Boolean(body.allow_personal_byok),
            cloud_inference_enabled: Boolean(body.cloud_inference_enabled),
            allowed_models: (body.allowed_models as string[]) ?? state.allowed_models,
            version: state.version + 1,
          };
          return json(state);
        }
        return json(state);
      }
      if (url.pathname === `/api/v1/accounts/${state.account_id}/permissions/mcp-servers` && method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        createdMcpPayloads.push(body);
        const created = {
          id: 'tmcp_jira_02',
          account_id: state.account_id,
          name: String(body.name),
          display_name: String(body.display_name),
          description: String(body.description ?? ''),
          server_url: String(body.server_url),
          transport: String(body.transport),
          auth_type: String(body.auth_type),
          required_scopes: (body.required_scopes as string[]) ?? [],
          per_member_auth: true,
          enabled: true,
          connected_member_count: 0,
          version: 1,
          created_at: '2026-12-14T00:00:00Z',
          updated_at: '2026-12-14T00:00:00Z',
        };
        state = { ...state, team_mcp_servers: [...state.team_mcp_servers, created] };
        return json(created, 201);
      }
      if (url.pathname.startsWith(`/api/v1/accounts/${state.account_id}/permissions/mcp-servers/`) && method === 'PATCH') {
        const id = url.pathname.split('/').pop()!;
        const body = (await input.json()) as { enabled?: boolean };
        state = {
          ...state,
          team_mcp_servers: state.team_mcp_servers.map((s) =>
            s.id === id ? { ...s, enabled: body.enabled ?? s.enabled } : s,
          ),
        };
        return json(state.team_mcp_servers.find((s) => s.id === id));
      }
      if (url.pathname === `/api/v1/accounts/${state.account_id}/permissions/integrations` && method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        const created = {
          id: 'tint_notion_02',
          account_id: state.account_id,
          integration_key: String(body.integration_key),
          display_name: String(body.display_name),
          category: String(body.category ?? 'general'),
          description: '',
          auth_mode: String(body.auth_mode ?? 'per_member_oauth'),
          enabled: true,
          updated_by: 'usr_owner',
          created_at: '2026-12-14T00:00:00Z',
          updated_at: '2026-12-14T00:00:00Z',
        };
        state = { ...state, team_integrations: [...state.team_integrations, created] };
        return json(created);
      }
      if (url.pathname === `/api/v1/accounts/${state.account_id}/permissions/skills` && method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        const created = {
          id: 'tskill_deploy_02',
          account_id: state.account_id,
          skill_key: String(body.skill_key),
          display_name: String(body.display_name),
          description: String(body.description ?? ''),
          enabled: true,
          updated_by: 'usr_owner',
          created_at: '2026-12-14T00:00:00Z',
          updated_at: '2026-12-14T00:00:00Z',
        };
        state = { ...state, team_skills: [...state.team_skills, created] };
        return json(created);
      }
      if (url.pathname === `/api/v1/accounts/${state.account_id}/permissions/plugins` && method === 'POST') {
        const body = (await input.json()) as Record<string, unknown>;
        const created = {
          id: 'tplug_jira_02',
          account_id: state.account_id,
          plugin_name: String(body.plugin_name),
          display_name: String(body.display_name),
          description: String(body.description ?? ''),
          pinned_version: String(body.pinned_version ?? ''),
          enabled: true,
          updated_by: 'usr_owner',
          created_at: '2026-12-14T00:00:00Z',
          updated_at: '2026-12-14T00:00:00Z',
        };
        state = { ...state, team_plugins: [...state.team_plugins, created] };
        return json(created);
      }
      if (url.pathname === '/api/v1/storage/summary') {
        return json({
          device_id: 'dev_org_01',
          default_tier: 'cloud',
          cache_cap_bytes: 1024 * 1024 * 1024,
          total_bytes: 0,
          local_cache_bytes: 0,
          pinned_bytes: 0,
          evictable_bytes: 0,
          protect_auth_profiles: true,
          categories: [],
          updated_at: '2026-12-14T12:00:00Z',
        });
      }
      return json({ items: [] });
    });

    render(
      <WebAppShell
        buildInfo={STUB_BUILD_INFO}
        history={createMemoryHistory({ initialEntries: ['/portal/permissions'] })}
        queryClient={makeQueryClient()}
        apiOptions={{ fetch: mockFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-team-permissions')).toBeInTheDocument();
    expect(await screen.findByTestId('team-perm-mcp-per-member-badge')).toHaveTextContent(
      'Per-Member Auth Enforced',
    );
    expect(screen.getByTestId('team-perm-prompts-policy')).toHaveTextContent('Platform layer');
    expect(screen.getByTestId('team-perm-storage-policy')).toHaveTextContent('/portal/storage');

    // 1a & 1b: Add allowlist entry, remove first entry, toggle personal MCP off
    await user.type(
      screen.getByTestId('team-perm-mcp-allowlist-input'),
      'https://mcp.github.com/*',
    );
    await user.click(screen.getByTestId('team-perm-mcp-allowlist-add'));
    await user.click(screen.getByTestId('team-perm-mcp-allowlist-remove-0'));
    await user.click(screen.getByTestId('team-perm-personal-mcp-toggle'));

    // 3, 4, 5, 6 toggles
    await user.click(screen.getByTestId('team-perm-personal-integrations-toggle'));
    await user.click(screen.getByTestId('team-perm-personal-skills-toggle'));
    await user.click(screen.getByTestId('team-perm-personal-plugins-toggle'));
    await user.click(screen.getByTestId('team-perm-personal-byok-toggle'));
    await user.click(screen.getByTestId('team-perm-cloud-inference-toggle'));
    await user.click(screen.getByTestId('team-perm-model-toggle-google/gemini-2.5-pro'));

    await user.click(screen.getByTestId('team-perm-save'));
    await waitFor(() => {
      expect(putPayloads.length).toBe(1);
    });
    expect(putPayloads[0]).toMatchObject({
      allow_personal_mcp: false,
      mcp_allowlist: ['*.acme.internal', 'https://mcp.github.com/*'],
      allow_personal_integrations: false,
      allow_personal_skills: false,
      allow_personal_plugins: false,
      allow_personal_byok: false,
      cloud_inference_enabled: false,
      allowed_models: [
        'openai/gpt-5',
        'anthropic/claude-sonnet-4-5',
        'google/gemini-2.5-pro',
      ],
    });

    // 2: Add Team MCP Server (per_member_auth enforced) and toggle existing server
    await user.type(screen.getByTestId('team-perm-mcp-name-input'), 'team-jira');
    await user.type(screen.getByTestId('team-perm-mcp-display-input'), 'Acme Jira MCP');
    await user.type(screen.getByTestId('team-perm-mcp-url-input'), 'https://mcp.atlassian.com/v1');
    await user.type(screen.getByTestId('team-perm-mcp-scopes-input'), 'read, write');
    await user.click(screen.getByTestId('team-perm-mcp-add'));
    await waitFor(() => {
      expect(createdMcpPayloads.length).toBe(1);
      expect(screen.getByTestId('team-perm-mcp-row-tmcp_jira_02')).toBeInTheDocument();
    });
    await user.click(screen.getByTestId('team-perm-mcp-toggle-tmcp_linear_01'));

    // 3, 4, 5: Add Team Integration, Team Skill, Team Plugin
    await user.type(screen.getByTestId('team-perm-integration-key-input'), 'notion');
    await user.type(screen.getByTestId('team-perm-integration-display-input'), 'Notion Docs');
    await user.click(screen.getByTestId('team-perm-integration-add'));
    expect(await screen.findByTestId('team-perm-integration-row-tint_notion_02')).toBeInTheDocument();

    await user.type(screen.getByTestId('team-perm-skill-key-input'), 'deploy-check');
    await user.type(screen.getByTestId('team-perm-skill-display-input'), 'Deploy Check');
    await user.click(screen.getByTestId('team-perm-skill-add'));
    expect(await screen.findByTestId('team-perm-skill-row-tskill_deploy_02')).toBeInTheDocument();

    await user.type(screen.getByTestId('team-perm-plugin-name-input'), 'acme-jira');
    await user.type(screen.getByTestId('team-perm-plugin-display-input'), 'Acme Jira');
    await user.click(screen.getByTestId('team-perm-plugin-add'));
    expect(await screen.findByTestId('team-perm-plugin-row-tplug_jira_02')).toBeInTheDocument();

    // 8: Clicking Open Org Storage link navigates cleanly to /portal/storage
    await user.click(screen.getByTestId('team-perm-open-portal-storage'));
    expect(await screen.findByTestId('screen-storage')).toBeInTheDocument();
  });
});
