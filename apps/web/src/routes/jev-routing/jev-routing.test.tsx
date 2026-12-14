import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import {
  AuthProvider,
  createAuthController,
  toPermissionSet,
  type PermissionCheck,
} from '../../app/auth';
import {
  PersonalJevRoutingPanel,
  PlatformJevRoutingRoute,
  TeamJevRoutingRoute,
  type JevRoutingProfile,
  type MyJevRoutingConfig,
  type PlatformJevOverview,
  type TeamJevConfig,
} from './index';

function renderWithAuth({
  permissions,
  customFetch,
  children,
}: {
  permissions: PermissionCheck[];
  customFetch: typeof fetch;
  children: ReactNode;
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
        id: '01J00000000000000000ACME01',
        accountId: '01J0000000000000000000ACME',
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
        <AuthProvider controller={authController}>{children}</AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

function jsonResp(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

async function parseFetchCall(input: RequestInfo | URL, init?: RequestInit) {
  const url =
    typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
  const method = (
    init?.method ?? (input instanceof Request ? input.method : 'GET')
  ).toUpperCase();
  let body: Record<string, unknown> = {};
  if (method !== 'GET' && method !== 'HEAD' && method !== 'DELETE') {
    const raw =
      init?.body !== undefined
        ? String(init.body)
        : input instanceof Request
          ? await input.clone().text()
          : '';
    if (raw) {
      body = JSON.parse(raw) as Record<string, unknown>;
    }
  }
  return { url, method, body };
}

const AUTO_PROFILE: JevRoutingProfile = {
  id: '01J0000000000000000JEV0001',
  scope: 'platform',
  slug: 'auto',
  display_name: 'Auto',
  description: 'Default adaptive JEV routing across all eligible models.',
  is_system: true,
  enabled: true,
  cost_weight: 34,
  quality_weight: 33,
  latency_weight: 33,
  simple_max_chars: 400,
  complex_min_chars: 1800,
  max_cost_tier: 'flagship',
  candidate_models: ['cloud:google/gemini-2.5-flash'],
  routing_rules: { prefer_tools_model: true },
  version: 1,
  created_at: '2026-12-14T00:00:00Z',
  updated_at: '2026-12-14T00:00:00Z',
};

const COST_SAVINGS_PROFILE: JevRoutingProfile = {
  id: '01J0000000000000000JEV0002',
  scope: 'platform',
  slug: 'cost-savings',
  display_name: 'Cost Savings',
  description: 'Prefer economy and BYOK models while metering JEV dip.',
  is_system: false,
  enabled: true,
  cost_weight: 85,
  quality_weight: 10,
  latency_weight: 5,
  simple_max_chars: 800,
  complex_min_chars: 4000,
  max_cost_tier: 'standard',
  candidate_models: ['team_byok:openai/gpt-4o-mini'],
  routing_rules: { prefer_byok: true },
  version: 1,
  created_at: '2026-12-14T00:00:00Z',
  updated_at: '2026-12-14T00:00:00Z',
};

afterEach(() => {
  cleanup();
});

describe('CR-037 S57 Platform Admin: Auto & Routing Profiles (JEV)', () => {
  it('AC3: renders JEV dip metrics, updates dip fee pricing, reveals EntityLabel ULID, and manages Platform profiles', async () => {
    const user = userEvent.setup();
    let overview: PlatformJevOverview = {
      settings: {
        enabled: true,
        classifier_model: 'gemini-2.5-flash',
        dip_fee_micros: 500,
        dip_sku: 'jev-decision-dip',
        dip_price_per_1k_usd: '$0.5000',
        include_classifier_tokens: true,
        version: 1,
        updated_by: 'platform-admin@hugo.local',
        updated_at: '2026-12-14T00:00:00Z',
      },
      classifier_candidates: ['gemini-2.5-flash', 'gemini-3-flash'],
      metrics: {
        total_dips: 42,
        cloud_dips_billed: 17,
        byok_dips_billed: 25,
        team_byok_dips_billed: 18,
        personal_byok_dips_billed: 7,
        total_dip_revenue_micros: 23500,
      },
      profiles: [AUTO_PROFILE, COST_SAVINGS_PROFILE],
    };

    const customFetch: typeof fetch = async (input, init) => {
      const { url, method, body } = await parseFetchCall(input, init);

      if (url.endsWith('/api/v1/platform/jev') && method === 'GET') {
        return jsonResp(overview);
      }
      if (url.endsWith('/api/v1/platform/jev/settings') && method === 'PUT') {
        overview = {
          ...overview,
          settings: {
            ...overview.settings,
            enabled: Boolean(body.enabled),
            classifier_model: String(body.classifier_model),
            dip_fee_micros: Number(body.dip_fee_micros),
            version: overview.settings.version + 1,
          },
        };
        return jsonResp(overview.settings);
      }
      if (url.endsWith('/api/v1/platform/jev/profiles') && method === 'POST') {
        const created: JevRoutingProfile = {
          ...COST_SAVINGS_PROFILE,
          id: '01J0000000000000000JEV0099',
          slug: String(body.slug),
          display_name: String(body.display_name),
          description: String(body.description ?? ''),
          is_system: false,
        };
        overview = { ...overview, profiles: [...overview.profiles, created] };
        return jsonResp(created, 201);
      }
      if (url.includes('/api/v1/platform/jev/profiles/') && method === 'DELETE') {
        const id = url.split('/').pop() ?? '';
        overview = { ...overview, profiles: overview.profiles.filter((p) => p.id !== id) };
        return new Response(null, { status: 204 });
      }
      return jsonResp({ detail: `unhandled ${method} ${url}` }, 404);
    };

    renderWithAuth({
      permissions: [
        { obj: 'platform_jev', act: 'read' },
        { obj: 'platform_jev', act: 'write' },
      ],
      customFetch,
      children: <PlatformJevRoutingRoute />,
    });

    // Dip summary metrics render accurately including BYOK dips billed.
    expect(await screen.findByTestId('platform-jev-metric-total-dips')).toHaveTextContent('42');
    expect(screen.getByTestId('platform-jev-metric-byok-dips')).toHaveTextContent('25');
    expect(screen.getByTestId('platform-jev-metric-cloud-dips')).toHaveTextContent('17');

    // CR-032 EntityLabel reveals ULID on click while showing human-readable display name by default.
    const autoLabel = screen.getByTestId('platform-jev-profile-label-auto');
    expect(autoLabel).toHaveTextContent('Auto');
    await user.click(autoLabel);
    expect(await screen.findByText(AUTO_PROFILE.id)).toBeInTheDocument();

    // System Auto profile has NO delete button; Cost Savings has delete button.
    expect(
      screen.queryByTestId(`platform-jev-profile-delete-${AUTO_PROFILE.id}`),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId(`platform-jev-profile-delete-${COST_SAVINGS_PROFILE.id}`),
    ).toBeInTheDocument();

    // Update dip fee & save Platform settings.
    const feeInput = screen.getByTestId('platform-jev-dip-fee-input');
    await user.clear(feeInput);
    await user.type(feeInput, '1200');
    await user.click(screen.getByTestId('platform-jev-settings-save'));
    expect(await screen.findByTestId('platform-jev-feedback')).toHaveTextContent(
      'synced to price_list',
    );

    // Create a new Platform profile via modal.
    await user.click(screen.getByTestId('platform-jev-profile-create'));
    await user.type(screen.getByTestId('platform-jev-profile-input-name'), 'Fast Triage');
    await user.click(screen.getByTestId('platform-jev-profile-submit'));
    expect(await screen.findByText('Fast Triage')).toBeInTheDocument();

    // Delete the newly created non-system profile.
    await user.click(
      screen.getByTestId('platform-jev-profile-delete-01J0000000000000000JEV0099'),
    );
    expect(await screen.findByTestId('platform-jev-feedback')).toHaveTextContent(
      'Deleted Platform profile Fast Triage',
    );
  });

  it('hides Platform write controls when caller only has platform_jev:read', async () => {
    const customFetch: typeof fetch = async () =>
      jsonResp({
        settings: {
          id: 'default',
          enabled: true,
          classifier_model: 'gemini-2.5-flash',
          dip_fee_micros: 500,
          dip_sku: 'jev-decision-dip',
          dip_price_per_1k_usd: '$0.5000',
          include_classifier_tokens: true,
          version: 1,
          updated_at: '2026-12-14T00:00:00Z',
        },
        classifier_candidates: ['gemini-2.5-flash'],
        metrics: {
          total_dips: 0,
          cloud_dips_billed: 0,
          byok_dips_billed: 0,
          team_byok_dips_billed: 0,
          personal_byok_dips_billed: 0,
          total_dip_revenue_micros: 0,
        },
        profiles: [AUTO_PROFILE],
      });

    renderWithAuth({
      permissions: [{ obj: 'platform_jev', act: 'read' }],
      customFetch,
      children: <PlatformJevRoutingRoute />,
    });

    await screen.findByTestId('screen-platform-jev-routing');
    expect(screen.queryByTestId('platform-jev-settings-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('platform-jev-profile-create')).not.toBeInTheDocument();
  });
});

describe('CR-037 S58 Team / Org Portal: Team Routing Profiles (JEV)', () => {
  it('AC4 & AC1/AC2: toggles allow_personal_routing_profiles, manages Team profiles, and previews JEV Dip vs Direct Zero Dip', async () => {
    const user = userEvent.setup();
    let teamCfg: TeamJevConfig = {
      account_id: '01J0000000000000000000ACME',
      account_name: 'Acme Corp',
      account_kind: 'org',
      jev_enabled: true,
      dip_fee_micros: 500,
      allow_personal_routing_profiles: true,
      platform_profiles_configured: true,
      enabled_platform_profile_ids: [AUTO_PROFILE.id, COST_SAVINGS_PROFILE.id],
      platform_profiles: [
        { profile: AUTO_PROFILE, enabled_for_team: true },
        { profile: COST_SAVINGS_PROFILE, enabled_for_team: true },
      ],
      team_profiles: [],
      version: 1,
      updated_by: 'owner@acme.test',
      updated_at: '2026-12-14T00:00:00Z',
    };

    const customFetch: typeof fetch = async (input, init) => {
      const { url, method, body } = await parseFetchCall(input, init);

      if (url.endsWith('/api/v1/team/jev') && method === 'GET') {
        return jsonResp(teamCfg);
      }
      if (url.endsWith('/api/v1/team/jev/policy') && method === 'PUT') {
        const enabledIds = new Set((body.enabled_platform_profile_ids as string[] | undefined) ?? []);
        teamCfg = {
          ...teamCfg,
          allow_personal_routing_profiles: Boolean(body.allow_personal_routing_profiles),
          platform_profiles: teamCfg.platform_profiles.map((item) => ({
            ...item,
            enabled_for_team: enabledIds.has(item.profile.id),
          })),
          version: teamCfg.version + 1,
        };
        return jsonResp(teamCfg);
      }
      if (url.endsWith('/api/v1/team/jev/profiles') && method === 'POST') {
        const created: JevRoutingProfile = {
          ...COST_SAVINGS_PROFILE,
          id: '01J0000000000000000JEVTEAM',
          scope: 'team',
          account_id: teamCfg.account_id,
          slug: String(body.slug),
          display_name: String(body.display_name),
        };
        teamCfg = { ...teamCfg, team_profiles: [...teamCfg.team_profiles, created] };
        return jsonResp(created, 201);
      }
      if (url.endsWith('/api/v1/inference/jev/decide') && method === 'POST') {
        if (body.selection_mode === 'direct') {
          return jsonResp({
            selection_mode: 'direct',
            jev_invoked: false,
            resolved_model: 'cloud:google/gemini-2.5-flash',
            resolved_model_display_name: 'Gemini 2.5 Flash',
            resolved_provider: 'google',
            reasoning_tier: 'medium',
            key_source: 'cloud_bifrost',
            completion_billing_source: 'hugo_cloud',
            dip_billed: false,
            dip_cost_micros: 0,
            dip_sku: 'jev-decision-dip',
            rationale: 'Direct model selected; JEV bypassed with zero dip charge.',
          });
        }
        return jsonResp({
          selection_mode: body.selection_mode,
          jev_invoked: true,
          resolved_model: 'team_byok:openai/gpt-4o-mini',
          resolved_model_display_name: 'GPT-4o Mini (Team BYOK)',
          resolved_provider: 'openai',
          reasoning_tier: 'low',
          key_source: 'team_byok',
          completion_billing_source: 'tenant_byok',
          dip_billed: false,
          dip_cost_micros: 520,
          dip_sku: 'jev-decision-dip',
          rationale: 'Selected Team BYOK model; JEV dip is still billed to HuGo Cloud.',
        });
      }
      return jsonResp({ detail: `unhandled ${method} ${url}` }, 404);
    };

    renderWithAuth({
      permissions: [
        { obj: 'team_jev', act: 'read' },
        { obj: 'team_jev', act: 'admin' },
        { obj: 'inference', act: 'use' },
      ],
      customFetch,
      children: <TeamJevRoutingRoute />,
    });

    // Toggle allow_personal_routing_profiles off and save Team policy.
    const allowPersonal = await screen.findByTestId('team-jev-allow-personal-toggle');
    expect(allowPersonal).toBeChecked();
    await user.click(allowPersonal);
    await user.click(screen.getByTestId('team-jev-policy-save'));
    expect(await screen.findByTestId('team-jev-feedback')).toHaveTextContent(
      'Team JEV routing policy',
    );
    expect(screen.getByText('Personal Profiles Blocked')).toBeInTheDocument();

    // Create a Team-Specific Custom Profile ("Acme Cost Savings").
    await user.click(screen.getByTestId('team-jev-profile-create'));
    await user.type(screen.getByTestId('team-jev-profile-input-name'), 'Acme Cost Savings');
    await user.click(screen.getByTestId('team-jev-profile-submit'));
    expect(await screen.findByText('Acme Cost Savings')).toBeInTheDocument();

    // Run JEV Preview in Auto mode -> BYOK selected, JEV Dip estimated > $0.
    await user.click(screen.getByTestId('team-jev-test-run'));
    const autoResult = await screen.findByTestId('team-jev-test-result');
    expect(
      within(autoResult).getByText(/Key: team_byok · Completion: tenant_byok/i),
    ).toBeInTheDocument();
    expect(within(autoResult).getByText(/JEV Dip Est\./i)).toBeInTheDocument();

    // Switch preview to Direct model -> Direct · No JEV dip ($0.00)!
    await user.selectOptions(screen.getByTestId('team-jev-test-mode'), 'direct');
    await user.click(screen.getByTestId('team-jev-test-run'));
    const directResult = await screen.findByTestId('team-jev-test-result');
    expect(within(directResult).getByText(/Direct · No JEV dip/i)).toBeInTheDocument();
  });

  it('shows Org-required notice when personal account receives 403 team_jev_org_required', async () => {
    const customFetch: typeof fetch = async () =>
      jsonResp(
        {
          code: 'team_jev_org_required',
          detail: 'Team JEV routing governance is only available on organization accounts.',
        },
        403,
      );

    renderWithAuth({
      permissions: [{ obj: 'team_jev', act: 'read' }],
      customFetch,
      children: <TeamJevRoutingRoute />,
    });

    expect(
      await screen.findByText('Team Routing Profiles require an Organization Account'),
    ).toBeInTheDocument();
  });
});

describe('CR-037 Level 3: PersonalJevRoutingPanel (Individual & Org Member Policy Gating)', () => {
  it('AC5: disables personal profile creation and displays Team policy notice when disabled by Team Admin', async () => {
    const myCfg: MyJevRoutingConfig = {
      account_id: '01J0000000000000000000ACME',
      account_name: 'Acme Corp',
      account_kind: 'org',
      user_id: '01J00000000000000000MEM001',
      user_display_name: 'Member One',
      jev_enabled: true,
      dip_fee_micros: 500,
      can_manage_personal_profiles: false,
      personal_profiles_policy_notice:
        'Individual custom JEV routing profiles are disabled by your Team/Org Admin.',
      platform_profiles: [AUTO_PROFILE, COST_SAVINGS_PROFILE],
      team_profiles: [],
      personal_profiles: [],
    };

    renderWithAuth({
      permissions: [
        { obj: 'user_jev', act: 'read' },
        { obj: 'user_jev', act: 'write' },
      ],
      customFetch: async () => jsonResp(myCfg),
      children: <PersonalJevRoutingPanel />,
    });

    expect(await screen.findByTestId('my-jev-policy-notice')).toHaveTextContent(
      'disabled by your Team/Org Admin',
    );
    expect(screen.getByTestId('my-jev-profile-create')).toBeDisabled();
  });

  it('AC5: creates and deletes a Personal custom routing profile when enabled', async () => {
    const user = userEvent.setup();
    let myCfg: MyJevRoutingConfig = {
      account_id: '01J0000000000000000000GLOB',
      account_name: 'Personal Workspace',
      account_kind: 'personal',
      user_id: '01J00000000000000000IND001',
      user_display_name: 'Indie Dev',
      jev_enabled: true,
      dip_fee_micros: 500,
      can_manage_personal_profiles: true,
      personal_profiles_policy_notice:
        'Individual accounts may create and maintain personal custom JEV routing profiles.',
      platform_profiles: [AUTO_PROFILE],
      team_profiles: [],
      personal_profiles: [],
    };

    const customFetch: typeof fetch = async (input, init) => {
      const { url, method, body } = await parseFetchCall(input, init);
      if (url.endsWith('/api/v1/me/jev') && method === 'GET') {
        return jsonResp(myCfg);
      }
      if (url.endsWith('/api/v1/me/jev/profiles') && method === 'POST') {
        const created: JevRoutingProfile = {
          ...COST_SAVINGS_PROFILE,
          id: '01J0000000000000000JEVPERS',
          scope: 'individual',
          slug: String(body.slug),
          display_name: String(body.display_name),
        };
        myCfg = { ...myCfg, personal_profiles: [...myCfg.personal_profiles, created] };
        return jsonResp(created, 201);
      }
      if (url.includes('/api/v1/me/jev/profiles/') && method === 'DELETE') {
        const id = url.split('/').pop() ?? '';
        myCfg = { ...myCfg, personal_profiles: myCfg.personal_profiles.filter((p) => p.id !== id) };
        return new Response(null, { status: 204 });
      }
      return jsonResp({ detail: 'not found' }, 404);
    };

    renderWithAuth({
      permissions: [
        { obj: 'user_jev', act: 'read' },
        { obj: 'user_jev', act: 'write' },
      ],
      customFetch,
      children: <PersonalJevRoutingPanel />,
    });

    const addBtn = await screen.findByTestId('my-jev-profile-create');
    expect(addBtn).toBeEnabled();
    await user.click(addBtn);
    await user.type(screen.getByTestId('my-jev-profile-input-name'), 'My Fast Research');
    await user.click(screen.getByTestId('my-jev-profile-submit'));
    expect(await screen.findByText('My Fast Research')).toBeInTheDocument();

    await user.click(screen.getByTestId('my-jev-profile-delete-01J0000000000000000JEVPERS'));
    expect(await screen.findByTestId('my-jev-feedback')).toHaveTextContent(
      'Deleted personal JEV profile My Fast Research',
    );
  });
});
