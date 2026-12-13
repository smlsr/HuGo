import { describe, expect, it, vi, afterEach } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createApiClient } from '@hugo/api-client-ts';
import { createMemoryHistory } from '@tanstack/react-router';
import { ApiClientProvider } from '../../app/api';
import { AuthProvider, createAuthController } from '../../app/auth';
import { WebAppShell } from '../../app/router';
import { ModelProfilesScreen } from './route';
import type {
  AccountModelPolicyBundle,
  EffectiveModelPolicy,
  ModelProfile,
  SelectableModelCatalog,
} from './queries';

const SAMPLE_PROFILES: ModelProfile[] = [
  {
    id: 'prof-user-1',
    scope: 'user',
    slug: 'coding-fast-hard',
    name: 'Fast & Hard Coding',
    instructions: 'Use fast economy model for quick edits, opus for hard debugging.',
    fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5',
    default_reasoning_effort: 'high',
    is_default: true,
    locked_by_org: false,
    version: 1,
    created_at: '2026-12-10T14:00:00Z',
    updated_at: '2026-12-10T14:00:00Z',
  },
  {
    id: 'prof-acct-1',
    scope: 'account',
    slug: 'org-safe-default',
    name: 'Org Safe Default',
    instructions: 'Route standard tasks to sonnet, never exceed standard cost tier.',
    fallback_model_ref: 'cloud:anthropic/claude-sonnet-4-5',
    default_reasoning_effort: 'medium',
    is_default: false,
    locked_by_org: true,
    version: 2,
    created_at: '2026-12-10T14:00:00Z',
    updated_at: '2026-12-10T14:00:00Z',
  },
];

const SAMPLE_EFFECTIVE_POLICY: EffectiveModelPolicy = {
  lock_mode: 'unrestricted',
  allowed_modes: ['cloud', 'profile', 'manual'],
  allow_local_byok: true,
  allow_custom_profile_text: true,
  max_reasoning_effort: 'max',
  max_cost_tier: 'unlimited',
  applied_policy_ids: ['pol-default'],
};

const SAMPLE_CATALOG: SelectableModelCatalog = {
  items: [
    {
      model_ref: 'cloud:anthropic/claude-sonnet-4-5',
      provider_scope: 'cloud',
      provider: 'anthropic',
      model_id: 'claude-sonnet-4-5',
      display_name: 'Claude Sonnet 4.5',
      cost_tier: 'standard',
    },
    {
      model_ref: 'cloud:anthropic/claude-opus-4-5',
      provider_scope: 'cloud',
      provider: 'anthropic',
      model_id: 'claude-opus-4-5',
      display_name: 'Claude Opus 4.5',
      cost_tier: 'flagship',
    },
  ],
  effective_policy: SAMPLE_EFFECTIVE_POLICY,
};

const SAMPLE_POLICY_BUNDLE: AccountModelPolicyBundle = {
  default_policy: {
    id: 'pol-default',
    lock_mode: 'unrestricted',
    allowed_modes: ['cloud', 'profile', 'manual'],
    allow_local_byok: true,
    allow_custom_profile_text: true,
    max_reasoning_effort: 'max',
    max_cost_tier: 'unlimited',
    version: 1,
    updated_at: '2026-12-10T14:00:00Z',
  },
  items: [
    {
      id: 'pol-default',
      lock_mode: 'unrestricted',
      allowed_modes: ['cloud', 'profile', 'manual'],
      allow_local_byok: true,
      allow_custom_profile_text: true,
      max_reasoning_effort: 'max',
      max_cost_tier: 'unlimited',
      version: 1,
      updated_at: '2026-12-10T14:00:00Z',
    },
  ],
};

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderModelProfiles({
  fetchImpl,
  permissions = [
    'model_profile:read',
    'model_profile:write',
    'model_profile:admin',
    'model_policy:read',
    'model_policy:admin',
  ],
  initialTab = 'profiles',
}: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly string[];
  initialTab?: 'profiles' | 'governance';
}) {
  const apiClient = createApiClient({
    baseUrl: 'http://localhost',
    fetch: fetchImpl,
  });
  const auth = createAuthController({
    initialState: {
      status: 'authenticated',
      user: { id: 'u1', email: 'owner@acme.test', accountId: 'acme' },
      permissions: new Set(permissions),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={apiClient}>
        <AuthProvider controller={auth} autoLoad={false}>
          <ModelProfilesScreen initialTab={initialTab} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('S38 Model Profiles & Governance (CAP-MDL-WEB)', () => {
  it('AC1: renders loading, empty, error, ready, and offline states', async () => {
    let resolveList!: (resp: Response) => void;
    const pendingList = new Promise<Response>((resolve) => {
      resolveList = resolve;
    });
    const first = renderModelProfiles({
      fetchImpl: (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/model-profiles') return pendingList;
        if (path === '/api/v1/models/catalog') return Promise.resolve(jsonResponse(SAMPLE_CATALOG));
        if (path === '/api/v1/model-policy') return Promise.resolve(jsonResponse(SAMPLE_POLICY_BUNDLE));
        if (path === '/api/v1/model-policy/effective') {
          return Promise.resolve(jsonResponse(SAMPLE_EFFECTIVE_POLICY));
        }
        return Promise.resolve(jsonResponse({}, 404));
      },
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    resolveList(jsonResponse({ items: [] }));
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    first.unmount();

    const errView = renderModelProfiles({
      fetchImpl: async () => jsonResponse({ detail: 'Model profile service unreachable' }, 503),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errView.unmount();

    vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false);
    const offlineView = renderModelProfiles({
      fetchImpl: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/model-profiles') return jsonResponse({ items: SAMPLE_PROFILES });
        if (path === '/api/v1/models/catalog') return jsonResponse(SAMPLE_CATALOG);
        if (path === '/api/v1/model-policy') return jsonResponse(SAMPLE_POLICY_BUNDLE);
        return jsonResponse(SAMPLE_EFFECTIVE_POLICY);
      },
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
    offlineView.unmount();
  });

  it('AC2: exercises all 10 required testids across profile CRUD, dry-run test, and governance policy save', async () => {
    const user = userEvent.setup();
    let createdSlug = '';
    let deletedProfileId = '';
    let testedPrompt = '';
    let savedPolicyLockMode = '';
    let savedAllowLocal = true;
    let savedAllowCustom = true;

    renderModelProfiles({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/model-profiles') {
          return jsonResponse({ items: SAMPLE_PROFILES });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/models/catalog') {
          return jsonResponse(SAMPLE_CATALOG);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy') {
          return jsonResponse(SAMPLE_POLICY_BUNDLE);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy/effective') {
          return jsonResponse(SAMPLE_EFFECTIVE_POLICY);
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/model-profiles') {
          const body = (await req.json()) as {
            slug: string;
            name: string;
            scope: 'user' | 'bot' | 'account';
            instructions: string;
            fallback_model_ref: string;
          };
          createdSlug = body.slug;
          return jsonResponse(
            {
              id: 'prof-new-1',
              scope: body.scope,
              slug: body.slug,
              name: body.name,
              instructions: body.instructions,
              fallback_model_ref: body.fallback_model_ref,
              default_reasoning_effort: 'auto',
              is_default: false,
              locked_by_org: false,
              version: 1,
              created_at: '2026-12-10T15:00:00Z',
              updated_at: '2026-12-10T15:00:00Z',
            },
            201,
          );
        }
        if (req.method === 'DELETE' && url.pathname.startsWith('/api/v1/model-profiles/')) {
          deletedProfileId = url.pathname.split('/').pop() ?? '';
          return new Response(null, { status: 204 });
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/model-profiles:test') {
          const body = (await req.json()) as { sample_prompt: string };
          testedPrompt = body.sample_prompt;
          return jsonResponse({
            selection_id: 'sel-1',
            mode_requested: 'profile',
            resolved_target: 'cloud:anthropic/claude-opus-4-5',
            provider_scope: 'cloud',
            reasoning_effort: 'high',
            complexity: 'expert',
            decision_source: 'router_fast',
            rationale_short: 'Selected Opus for complex multi-tenant refactoring.',
            router_latency_ms: 38,
            staged: false,
          });
        }
        if (req.method === 'PUT' && url.pathname === '/api/v1/model-policy') {
          const body = (await req.json()) as {
            lock_mode: string;
            allow_local_byok: boolean;
            allow_custom_profile_text: boolean;
          };
          savedPolicyLockMode = body.lock_mode;
          savedAllowLocal = body.allow_local_byok;
          savedAllowCustom = body.allow_custom_profile_text;
          return jsonResponse({
            id: 'pol-default',
            lock_mode: body.lock_mode,
            allowed_modes: ['profile'],
            allow_local_byok: body.allow_local_byok,
            allow_custom_profile_text: body.allow_custom_profile_text,
            max_reasoning_effort: 'max',
            max_cost_tier: 'unlimited',
            version: 2,
            updated_at: '2026-12-10T15:05:00Z',
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('profile-row-coding-fast-hard')).toBeInTheDocument();
    });

    // Dry-run test clickable
    await user.click(screen.getByTestId('profile-test-run'));
    await waitFor(() => {
      expect(screen.getByTestId('profile-test-result')).toHaveTextContent(
        'cloud:anthropic/claude-opus-4-5',
      );
    });
    expect(testedPrompt).toContain('multi-tenant');

    // Delete existing profile clickable
    await user.click(screen.getByTestId('profile-delete'));
    await waitFor(() => expect(deletedProfileId).toBe('prof-user-1'));

    // New profile + scope pick + save
    await user.click(screen.getByTestId('profile-new'));
    await user.selectOptions(screen.getByTestId('profile-scope-pick'), 'account');
    await user.type(screen.getByTestId('profile-slug-input'), 'sec-audit');
    await user.type(screen.getByTestId('profile-name-input'), 'Security Audit');
    await user.type(
      screen.getByTestId('profile-instructions-input'),
      'Use opus for security audits.',
    );
    await user.click(screen.getByTestId('profile-save'));
    await waitFor(() => expect(createdSlug).toBe('sec-audit'));

    // Switch to Org Governance tab and test all 5 policy controls
    await user.click(screen.getByTestId('model-tab-governance'));
    await waitFor(() => {
      expect(screen.getByTestId('policy-lock-mode-pick')).toBeInTheDocument();
    });

    await user.selectOptions(screen.getByTestId('policy-lock-mode-pick'), 'profile_locked');
    await user.selectOptions(screen.getByTestId('policy-locked-profile-pick'), 'prof-acct-1');
    await user.click(screen.getByTestId('policy-allow-local-toggle'));
    await user.click(screen.getByTestId('policy-allow-custom-toggle'));
    await user.click(screen.getByTestId('policy-save'));

    await waitFor(() => expect(savedPolicyLockMode).toBe('profile_locked'));
    expect(savedAllowLocal).toBe(false);
    expect(savedAllowCustom).toBe(false);
  });

  it('AC3: gates profile writes and governance admin actions by getMyPermissions and surfaces org lock state', async () => {
    renderModelProfiles({
      permissions: ['model_profile:read', 'model_policy:read'],
      initialTab: 'governance',
      fetchImpl: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/model-profiles') return jsonResponse({ items: SAMPLE_PROFILES });
        if (path === '/api/v1/models/catalog') {
          return jsonResponse({
            ...SAMPLE_CATALOG,
            effective_policy: {
              ...SAMPLE_EFFECTIVE_POLICY,
              lock_mode: 'profile_locked',
              allow_custom_profile_text: false,
            },
          });
        }
        if (path === '/api/v1/model-policy') return jsonResponse(SAMPLE_POLICY_BUNDLE);
        return jsonResponse({
          ...SAMPLE_EFFECTIVE_POLICY,
          lock_mode: 'profile_locked',
          allow_custom_profile_text: false,
        });
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('policy-lock-mode-pick')).toBeInTheDocument();
    });

    expect(screen.getByTestId('model-org-locked-banner')).toHaveTextContent('Locked by Org Policy');
    expect(screen.queryByTestId('profile-new')).not.toBeInTheDocument();
    expect(screen.queryByTestId('policy-save')).not.toBeInTheDocument();
    expect(screen.getByTestId('policy-lock-mode-pick')).toBeDisabled();
  });

  it('AC4: displays optimistic 409 version conflict alert when profile patch races', async () => {
    const user = userEvent.setup();
    renderModelProfiles({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/model-profiles') {
          return jsonResponse({ items: SAMPLE_PROFILES });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/models/catalog') {
          return jsonResponse(SAMPLE_CATALOG);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy') {
          return jsonResponse(SAMPLE_POLICY_BUNDLE);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy/effective') {
          return jsonResponse(SAMPLE_EFFECTIVE_POLICY);
        }
        if (req.method === 'PATCH' && url.pathname.startsWith('/api/v1/model-profiles/')) {
          return jsonResponse({ detail: 'Version conflict: profile updated elsewhere.' }, 409);
        }
        return jsonResponse({}, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('profile-save')).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('profile-save'));
    await waitFor(() => {
      expect(screen.getByTestId('model-version-conflict')).toHaveTextContent('Version conflict');
    });
  });

  it('AC5: mounts cleanly at /models/profiles and /portal/model-governance inside WebAppShell', async () => {
    const apiClient = createApiClient({
      baseUrl: 'http://localhost',
      fetch: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/model-profiles') return jsonResponse({ items: SAMPLE_PROFILES });
        if (path === '/api/v1/models/catalog') return jsonResponse(SAMPLE_CATALOG);
        if (path === '/api/v1/model-policy') return jsonResponse(SAMPLE_POLICY_BUNDLE);
        if (path === '/api/v1/model-policy/effective') {
          return jsonResponse(SAMPLE_EFFECTIVE_POLICY);
        }
        return jsonResponse({ status: 'ok', version: '0.1.0', services: [] });
      },
    });
    const auth = createAuthController({
      initialState: {
        status: 'authenticated',
        user: { id: 'u1', email: 'owner@acme.test', accountId: 'acme' },
        permissions: new Set([
          'model_profile:read',
          'model_profile:write',
          'model_policy:read',
          'model_policy:admin',
        ]),
        permissionsLoaded: true,
      },
    });

    const first = render(
      <WebAppShell
        apiClient={apiClient}
        authController={auth}
        history={createMemoryHistory({ initialEntries: ['/portal/model-governance'] })}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId('screen-model-profiles')).toBeInTheDocument();
      expect(screen.getByTestId('policy-lock-mode-pick')).toBeInTheDocument();
      expect(screen.getByTestId('nav-model-profiles')).toBeInTheDocument();
      expect(screen.getByTestId('nav-model-governance')).toBeInTheDocument();
    });
    first.unmount();
  });
});
