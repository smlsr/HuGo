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
import { ByokModelsRoute, RevealableIdLabel } from './index';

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
        id: '01J00000000000000000ACME03',
        accountId: '01J0000000000000000000ACME',
        email: 'member@acme.test',
        name: 'Acme Member',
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

describe('RevealableIdLabel (CR-032 display name + hover/click ID toggle)', () => {
  it('shows human-readable display name by default, reveals ID on hover, toggles on click, and reverts on second click or outside click', async () => {
    const user = userEvent.setup();
    render(
      <div>
        <RevealableIdLabel
          label="Claude Sonnet 4.6"
          id="personal_byok:anthropic/claude-sonnet-4-6"
          testId="demo-reveal"
        />
        <button type="button" data-testid="outside-btn">
          Outside
        </button>
      </div>,
    );

    const btn = screen.getByTestId('demo-reveal');
    expect(btn).toHaveTextContent('Claude Sonnet 4.6');
    expect(btn).toHaveAttribute('title', 'ID: personal_byok:anthropic/claude-sonnet-4-6');

    // Hover exposes tooltip
    await user.hover(btn);
    expect(screen.getByTestId('demo-reveal-hover-id')).toHaveTextContent(
      'ID: personal_byok:anthropic/claude-sonnet-4-6',
    );
    await user.unhover(btn);

    // Click toggles to ID view
    await user.click(btn);
    expect(btn).toHaveTextContent('ID: personal_byok:anthropic/claude-sonnet-4-6');
    expect(btn).toHaveAttribute('aria-pressed', 'true');

    // Second click reverts to display name
    await user.click(btn);
    expect(btn).toHaveTextContent('Claude Sonnet 4.6');
    expect(btn).toHaveAttribute('aria-pressed', 'false');

    // Click toggles to ID, then clicking outside reverts to display name
    await user.click(btn);
    expect(btn).toHaveTextContent('ID: personal_byok:anthropic/claude-sonnet-4-6');
    await user.click(screen.getByTestId('outside-btn'));
    expect(btn).toHaveTextContent('Claude Sonnet 4.6');
  });
});

describe('S53 Personal BYOK & Bot Models (ByokModelsRoute)', () => {
  it('renders 3-tier available models, manages personal keys & models, and verifies oval padding', async () => {
    const user = userEvent.setup();

    let keys = [
      {
        id: '01J0000000000000000UBK0002',
        account_id: '01J0000000000000000000ACME',
        user_id: '01J00000000000000000ACME03',
        provider: 'openai',
        provider_display_name: 'OpenAI',
        label: 'Member Personal OpenAI Key',
        fingerprint: 'sha256:member-openai-v1',
        status: 'active',
        routing_plane: 'direct_provider',
        version: 1,
        created_at: '2026-12-13T12:00:00Z',
      },
    ];
    let models = [
      {
        id: '01J0000000000000000UBM0002',
        account_id: '01J0000000000000000000ACME',
        user_id: '01J00000000000000000ACME03',
        key_id: '01J0000000000000000UBK0002',
        key_label: 'Member Personal OpenAI Key',
        provider: 'openai',
        provider_display_name: 'OpenAI',
        model_id: 'gpt-4.1',
        display_name: 'GPT-4.1 (Personal)',
        model_ref: 'personal_byok:openai/gpt-4.1',
        routing_plane: 'direct_provider',
        enabled: true,
        supports_tools: true,
        supports_vision: true,
        context_window: 128000,
        created_at: '2026-12-13T12:00:00Z',
        updated_at: '2026-12-13T12:00:00Z',
      },
    ];

    const customFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const pathname = new URL(url, 'http://localhost').pathname;

      const rawBody = async () => {
        if (typeof init?.body === 'string') return init.body;
        if (input instanceof Request) return await input.clone().text();
        return '{}';
      };

      if (pathname === '/api/v1/me/byok/keys' && method === 'GET') {
        return new Response(JSON.stringify({ items: keys }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname === '/api/v1/me/byok/keys' && method === 'POST') {
        const body = JSON.parse((await rawBody()) || '{}');
        const created = {
          id: '01J0000000000000000UBK9999',
          account_id: '01J0000000000000000000ACME',
          user_id: '01J00000000000000000ACME03',
          provider: body.provider,
          provider_display_name: 'Anthropic',
          label: body.label,
          fingerprint: 'sha256:new-ant-key',
          status: 'active',
          routing_plane: 'direct_provider',
          version: 1,
          created_at: '2026-12-13T12:05:00Z',
        };
        keys = [...keys, created];
        return new Response(JSON.stringify(created), {
          status: 201,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname === '/api/v1/me/byok/models' && method === 'GET') {
        return new Response(JSON.stringify({ items: models }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname.startsWith('/api/v1/me/byok/models/') && method === 'PATCH') {
        const id = pathname.split('/').pop()!;
        const body = JSON.parse((await rawBody()) || '{}');
        models = models.map((m) => (m.id === id ? { ...m, enabled: body.enabled ?? m.enabled } : m));
        const found = models.find((m) => m.id === id);
        return new Response(JSON.stringify(found), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (pathname === '/api/v1/me/available-models' && method === 'GET') {
        return new Response(
          JSON.stringify({
            account_id: '01J0000000000000000000ACME',
            account_name: 'Acme Corp',
            account_kind: 'org',
            user_id: '01J00000000000000000ACME03',
            user_display_name: 'Acme Member',
            team_token_available: true,
            team_byok_available: true,
            bifrost_boundary_note:
              'Only HuGo Inference routes through Cloud Bifrost. Personal BYOK routes directly.',
            hugo_inference: [
              {
                model_ref: 'hugo/fast',
                display_name: 'HuGo Fast',
                provider: 'hugo',
                provider_display_name: 'HuGo Inference',
                tier: 'hugo_inference',
                routing_plane: 'cloud_bifrost',
                credential_owner: 'platform',
                enabled: true,
                supports_tools: true,
                supports_vision: true,
                context_window: 128000,
              },
            ],
            team_org: [
              {
                model_ref: 'team_byok:openai/gpt-4.1-mini',
                display_name: 'GPT-4.1 Mini (Team BYOK)',
                provider: 'openai',
                provider_display_name: 'OpenAI',
                tier: 'team_org',
                routing_plane: 'direct_provider',
                credential_owner: 'team_byok',
                key_id: '01J0000000000000000TBK0001',
                key_label: 'Acme Production OpenAI Key',
                enabled: true,
                supports_tools: true,
                supports_vision: true,
                context_window: 1047576,
              },
            ],
            personal_byok: models
              .filter((m) => m.enabled)
              .map((m) => ({
                model_ref: m.model_ref,
                display_name: m.display_name,
                provider: m.provider,
                provider_display_name: m.provider_display_name,
                tier: 'personal_byok',
                routing_plane: 'direct_provider',
                credential_owner: 'user_byok',
                key_id: m.key_id,
                key_label: m.key_label,
                enabled: m.enabled,
                supports_tools: m.supports_tools,
                supports_vision: m.supports_vision,
                context_window: m.context_window,
              })),
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };

    renderWithAuth({
      permissions: [
        { obj: 'user_byok', act: 'read' },
        { obj: 'user_byok', act: 'write' },
      ],
      customFetch,
      children: <ByokModelsRoute />,
    });

    // Human-readable Org, user, and 3-tier model display names are shown (not raw ULIDs)
    expect(await screen.findByTestId('my-byok-account-label')).toHaveTextContent('Acme Corp');
    expect(screen.getByTestId('my-byok-user-label')).toHaveTextContent('Acme Member');
    expect(screen.getByTestId('tier-group-hugo-inference')).toHaveTextContent('HuGo Fast');
    expect(screen.getByTestId('tier-group-team-org')).toHaveTextContent('GPT-4.1 Mini (Team BYOK)');
    expect(screen.getByTestId('tier-group-personal-byok')).toHaveTextContent('GPT-4.1 (Personal)');

    // Open add key form and verify >=14px oval input padding + write-only secret handling
    await user.click(screen.getByTestId('my-byok-key-add'));
    const labelInput = screen.getByTestId('my-byok-key-label');
    expect(labelInput.style.paddingLeft).toBe('16px');
    expect(labelInput.style.paddingRight).toBe('16px');

    await user.selectOptions(screen.getByTestId('my-byok-key-provider'), 'anthropic');
    await user.type(labelInput, 'My Anthropic Key');
    await user.type(screen.getByTestId('my-byok-key-secret'), 'sk-ant-test-secret-001');
    await user.click(screen.getByTestId('my-byok-key-submit'));

    expect(await screen.findByText('My Anthropic Key')).toBeInTheDocument();
    expect(document.body.textContent).not.toContain('sk-ant-test-secret-001');

    // Toggle personal model disabled
    await user.click(screen.getByTestId('my-byok-model-toggle-01J0000000000000000UBM0002'));
    expect(await screen.findByText('Enable')).toBeInTheDocument();
  });

  it('enforces Casbin user_byok:read deny (forbidden state)', () => {
    renderWithAuth({
      permissions: [{ obj: 'bot', act: 'read' }],
      customFetch: async () => new Response('{}', { status: 200 }),
      children: <ByokModelsRoute />,
    });
    expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
  });
});
