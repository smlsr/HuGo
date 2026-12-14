import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { cleanup, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import {
  AuthProvider,
  createAuthController,
  toPermissionSet,
  type PermissionCheck,
} from '../../app/auth';
import { TeamInferenceRoute } from './index';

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

afterEach(() => {
  cleanup();
});

describe('S52 Team / Org Inference & BYOK Governance (TeamInferenceRoute)', () => {
  it('renders Org display name, toggles Team/Org Token and enabled models, and adds a write-only Team BYOK key', async () => {
    const user = userEvent.setup();

    let state = {
      account_id: '01J0000000000000000000ACME',
      account_name: 'Acme Corp',
      account_kind: 'org',
      team_token_enabled: true,
      team_token_available: true,
      monthly_budget_micros: 250_000_000,
      remaining_budget_micros: 240_000_000,
      team_byok_enabled: true,
      enabled_models: ['hugo/fast', 'team_byok:openai/gpt-4.1-mini'],
      available_catalog_models: [
        {
          model_ref: 'hugo/fast',
          display_name: 'HuGo Fast',
          provider: 'hugo',
          provider_display_name: 'HuGo Inference',
          source: 'hugo_inference',
          routing_plane: 'cloud_bifrost',
          enabled: true,
        },
        {
          model_ref: 'gpt-5',
          display_name: 'GPT-5',
          provider: 'openai',
          provider_display_name: 'OpenAI',
          source: 'hugo_inference',
          routing_plane: 'cloud_bifrost',
          enabled: false,
        },
        {
          model_ref: 'team_byok:openai/gpt-4.1-mini',
          display_name: 'GPT-4.1 Mini (Team BYOK)',
          provider: 'openai',
          provider_display_name: 'OpenAI',
          source: 'team_byok',
          routing_plane: 'direct_provider',
          key_id: '01J0000000000000000TBK0001',
          key_label: 'Acme Production OpenAI Key',
          enabled: true,
        },
      ],
      byok_keys: [
        {
          id: '01J0000000000000000TBK0001',
          account_id: '01J0000000000000000000ACME',
          provider: 'openai',
          provider_display_name: 'OpenAI',
          label: 'Acme Production OpenAI Key',
          fingerprint: 'sha256:acme-openai-v1',
          status: 'active',
          routing_plane: 'direct_provider',
          version: 1,
          created_at: '2026-12-13T12:00:00Z',
        },
      ],
      version: 1,
      updated_at: '2026-12-13T12:00:00Z',
    };

    const customFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const pathname = new URL(url, 'http://localhost').pathname;

      const rawBody = async () => {
        if (typeof init?.body === 'string') return init.body;
        if (input instanceof Request) return await input.clone().text();
        return '{}';
      };

      if (pathname === '/api/v1/team/inference' && method === 'GET') {
        return new Response(JSON.stringify(state), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname === '/api/v1/team/inference' && method === 'PUT') {
        const body = JSON.parse((await rawBody()) || '{}');
        state = {
          ...state,
          team_token_enabled: body.team_token_enabled,
          team_token_available: body.team_token_enabled,
          team_byok_enabled: body.team_byok_enabled,
          monthly_budget_micros: body.monthly_budget_micros,
          enabled_models: body.enabled_models ?? [],
          version: state.version + 1,
        };
        return new Response(JSON.stringify(state), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname === '/api/v1/team/inference/byok-keys' && method === 'POST') {
        const body = JSON.parse((await rawBody()) || '{}');
        const created = {
          id: '01J0000000000000000TBK9999',
          account_id: '01J0000000000000000000ACME',
          provider: body.provider,
          provider_display_name: 'Anthropic',
          label: body.label,
          fingerprint: 'sha256:acme-ant-v1',
          status: 'active',
          routing_plane: 'direct_provider',
          version: 1,
          created_at: '2026-12-13T12:10:00Z',
        };
        state = { ...state, byok_keys: [...state.byok_keys, created] };
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    };

    renderWithAuth({
      permissions: [
        { obj: 'team_inference', act: 'read' },
        { obj: 'team_inference', act: 'admin' },
      ],
      customFetch,
      children: <TeamInferenceRoute />,
    });

    // Org name displayed (human-readable) and toggles to ID on click
    const orgLabel = await screen.findByTestId('team-inference-org-label');
    expect(orgLabel).toHaveTextContent('Acme Corp');
    await user.click(orgLabel);
    expect(orgLabel).toHaveTextContent('ID: 01J0000000000000000000ACME');
    await user.click(orgLabel);
    expect(orgLabel).toHaveTextContent('Acme Corp');

    // Toggle GPT-5 enabled and save Team policy
    await user.click(screen.getByTestId('team-model-toggle-gpt-5'));
    await user.click(screen.getByTestId('team-inference-save'));
    expect(await screen.findByTestId('team-inference-banner')).toHaveTextContent(
      'Team/Org inference policy saved',
    );

    // Add write-only Team BYOK key & check oval padding >=14px
    await user.click(screen.getByTestId('team-byok-key-add'));
    const labelInput = screen.getByTestId('team-byok-key-label');
    expect(labelInput.style.paddingLeft).toBe('16px');
    await user.selectOptions(screen.getByTestId('team-byok-key-provider'), 'anthropic');
    await user.type(labelInput, 'Acme Anthropic Team Key');
    await user.type(screen.getByTestId('team-byok-key-secret'), 'sk-ant-team-topsecret-001');
    await user.click(screen.getByTestId('team-byok-key-submit'));

    expect(await screen.findByText('Acme Anthropic Team Key')).toBeInTheDocument();
    expect(document.body.textContent).not.toContain('sk-ant-team-topsecret-001');
  });

  it('hides admin mutation buttons for non-admin member with team_inference:read only', async () => {
    const customFetch: typeof fetch = async () =>
      new Response(
        JSON.stringify({
          account_id: '01J0000000000000000000ACME',
          account_name: 'Acme Corp',
          account_kind: 'org',
          team_token_enabled: true,
          team_token_available: true,
          monthly_budget_micros: 250_000_000,
          remaining_budget_micros: 240_000_000,
          team_byok_enabled: true,
          enabled_models: ['hugo/fast'],
          available_catalog_models: [],
          byok_keys: [],
          version: 1,
          updated_at: '2026-12-13T12:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );

    renderWithAuth({
      permissions: [{ obj: 'team_inference', act: 'read' }],
      customFetch,
      children: <TeamInferenceRoute />,
    });

    expect(await screen.findByTestId('team-inference-org-label')).toHaveTextContent('Acme Corp');
    expect(screen.queryByTestId('team-inference-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('team-byok-key-add')).not.toBeInTheDocument();
  });

  it('enforces Casbin team_inference:read deny (forbidden state)', () => {
    renderWithAuth({
      permissions: [{ obj: 'bot', act: 'read' }],
      customFetch: async () => new Response('{}', { status: 200 }),
      children: <TeamInferenceRoute />,
    });
    expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
  });

  it('initializes checkboxes from server-evaluated m.enabled on uninitialized org and preserves unsaved draft across key refetch', async () => {
    const user = userEvent.setup();
    let capturedPut: Record<string, unknown> | null = null;
    let state = {
      account_id: '01J0000000000000000000ACME',
      account_name: 'Acme Corp',
      account_kind: 'org',
      team_token_enabled: true,
      team_token_available: true,
      monthly_budget_micros: 0,
      remaining_budget_micros: 0,
      team_byok_enabled: true,
      enabled_models: [] as string[],
      available_catalog_models: [
        {
          model_ref: 'cloud:hugo/fast',
          display_name: 'HuGo Fast',
          provider: 'hugo',
          provider_display_name: 'HuGo Inference',
          source: 'hugo_inference',
          routing_plane: 'cloud_bifrost',
          enabled: true,
        },
      ],
      byok_keys: [] as Array<Record<string, unknown>>,
      version: 0,
      updated_at: '2026-12-13T12:00:00Z',
    };

    const customFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const pathname = new URL(url, 'http://localhost').pathname;
      const rawBody = async () =>
        typeof init?.body === 'string' ? init.body : input instanceof Request ? await input.clone().text() : '{}';

      if (pathname === '/api/v1/team/inference' && method === 'GET') {
        return new Response(JSON.stringify(state), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname === '/api/v1/team/inference' && method === 'PUT') {
        capturedPut = JSON.parse((await rawBody()) || '{}');
        state = {
          ...state,
          enabled_models: (capturedPut?.enabled_models as string[]) ?? [],
          monthly_budget_micros: Number(capturedPut?.monthly_budget_micros ?? 0),
          version: state.version + 1,
        };
        return new Response(JSON.stringify(state), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname === '/api/v1/team/inference/byok-keys' && method === 'POST') {
        const body = JSON.parse((await rawBody()) || '{}');
        const created = {
          id: '01J0000000000000000TBK7777',
          account_id: '01J0000000000000000000ACME',
          provider: body.provider,
          provider_display_name: 'OpenAI',
          label: body.label,
          fingerprint: 'sha256:k7777',
          status: 'active',
          routing_plane: 'direct_provider',
          version: 1,
          created_at: '2026-12-13T12:05:00Z',
        };
        state = { ...state, byok_keys: [...state.byok_keys, created] };
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    };

    renderWithAuth({
      permissions: [
        { obj: 'team_inference', act: 'read' },
        { obj: 'team_inference', act: 'admin' },
      ],
      customFetch,
      children: <TeamInferenceRoute />,
    });

    const cb = (await screen.findByTestId('team-model-toggle-cloud:hugo/fast')) as HTMLInputElement;
    expect(cb.checked).toBe(true);

    // Edit budget draft to decimal amount, verify invalid budget is rejected before PUT!
    const budgetInput = screen.getByTestId('team-budget-input');
    await user.clear(budgetInput);
    await user.type(budgetInput, '-5');
    await user.click(screen.getByTestId('team-inference-save'));
    expect(await screen.findByTestId('team-inference-banner')).toHaveTextContent(
      'Enter a valid non-negative USD budget amount',
    );
    expect(capturedPut).toBeNull();

    await user.clear(budgetInput);
    await user.type(budgetInput, '420.5');

    await user.click(screen.getByTestId('team-byok-key-add'));
    await user.type(screen.getByTestId('team-byok-key-label'), 'Draft Safe Key');
    await user.type(screen.getByTestId('team-byok-key-secret'), 'sk-draft-safe-123');
    await user.click(screen.getByTestId('team-byok-key-submit'));
    expect(await screen.findByText('Draft Safe Key')).toBeInTheDocument();

    // Unsaved decimal budget edit must NOT have been wiped by key refetch
    expect((screen.getByTestId('team-budget-input') as HTMLInputElement).value).toBe('420.5');

    // Saving preserves server-enabled cloud:hugo/fast and sends exact decimal micros + expected_version: 0
    await user.click(screen.getByTestId('team-inference-save'));
    expect(await screen.findByTestId('team-inference-banner')).toHaveTextContent(
      'Team/Org inference policy saved',
    );
    expect(capturedPut).toMatchObject({
      expected_version: 0,
      monthly_budget_micros: 420_500_000,
      enabled_models: ['cloud:hugo/fast'],
    });
  });
});
