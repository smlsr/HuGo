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
  ModelGovernanceLiveEvent,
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
  permissionsLoaded = true,
  initialTab = 'profiles',
  subscribeToEvents,
}: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly string[];
  permissionsLoaded?: boolean;
  initialTab?: 'profiles' | 'governance';
  subscribeToEvents?: (listener: (event: ModelGovernanceLiveEvent) => void) => () => void;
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
      permissionsLoaded,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={apiClient}>
        <AuthProvider controller={auth} autoLoad={false}>
          <ModelProfilesScreen
            initialTab={initialTab}
            subscribeToEvents={subscribeToEvents}
          />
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

  it('AC6: enforces strict XOR on :test (profile_id only when saved, profile_text only when dirty)', async () => {
    const user = userEvent.setup();
    const testPayloads: Array<Record<string, unknown>> = [];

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
        if (req.method === 'POST' && url.pathname === '/api/v1/model-profiles:test') {
          testPayloads.push((await req.json()) as Record<string, unknown>);
          return jsonResponse({
            selection_id: 'sel-xor',
            mode_requested: 'profile',
            resolved_target: 'cloud:anthropic/claude-opus-4-5',
            provider_scope: 'cloud',
            reasoning_effort: 'high',
            decision_source: 'router_fast',
            staged: false,
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('profile-test-run')).toBeInTheDocument();
    });

    // Unmodified saved profile -> profile_id ONLY (no profile_text)
    await user.click(screen.getByTestId('profile-test-run'));
    await waitFor(() => expect(testPayloads).toHaveLength(1));
    expect(testPayloads[0]?.profile_id).toBe('prof-user-1');
    expect(testPayloads[0]?.profile_text).toBeUndefined();

    // Dirty instructions -> profile_text ONLY (no profile_id)
    await user.type(screen.getByTestId('profile-instructions-input'), ' Prefer concise output.');
    await user.click(screen.getByTestId('profile-test-run'));
    await waitFor(() => expect(testPayloads).toHaveLength(2));
    expect(testPayloads[1]?.profile_id).toBeUndefined();
    expect(String(testPayloads[1]?.profile_text)).toContain('Prefer concise output.');
  });

  it('AC7: waits for permissionsLoaded, reconciles single-permission tab, and renders shell-forbidden for approver', async () => {
    // Loading while permissionsLoaded is false
    const pendingPerms = renderModelProfiles({
      permissions: [],
      permissionsLoaded: false,
      fetchImpl: async () => jsonResponse({ items: [] }),
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.queryByTestId('shell-forbidden')).not.toBeInTheDocument();
    pendingPerms.unmount();

    // Approver holding neither model_profile:read nor model_policy:read -> shell-forbidden
    const approverView = renderModelProfiles({
      permissions: ['approval:read', 'approval:write'],
      permissionsLoaded: true,
      fetchImpl: async () => jsonResponse({ items: [] }),
    });
    expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
    approverView.unmount();

    // Caller with only model_policy:read reconciles initialTab="profiles" -> governance tab
    renderModelProfiles({
      permissions: ['model_policy:read'],
      permissionsLoaded: true,
      initialTab: 'profiles',
      fetchImpl: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/model-policy') return jsonResponse(SAMPLE_POLICY_BUNDLE);
        if (path === '/api/v1/model-policy/effective') return jsonResponse(SAMPLE_EFFECTIVE_POLICY);
        return jsonResponse({ detail: 'forbidden' }, 403);
      },
    });
    await waitFor(() => {
      expect(screen.getByTestId('policy-lock-mode-pick')).toBeInTheDocument();
    });
  });

  it('AC8: merges full policy row per scope, validates cloud: prefix, and enforces lock-mode rules on PUT', async () => {
    const user = userEvent.setup();
    const putBodies: Array<Record<string, unknown>> = [];

    const richBundle: AccountModelPolicyBundle = {
      default_policy: {
        id: 'pol-default',
        lock_mode: 'curated',
        allowed_modes: ['cloud', 'profile'],
        default_cloud_model: 'cloud:anthropic/claude-sonnet-4-5',
        allowed_cloud_models: ['cloud:anthropic/claude-sonnet-4-5'],
        allowed_local_providers: ['ollama'],
        allow_local_byok: true,
        allow_custom_profile_text: true,
        max_reasoning_effort: 'high',
        max_cost_tier: 'standard',
        version: 4,
        updated_at: '2026-12-10T14:00:00Z',
      },
      items: [
        {
          id: 'pol-bot-override',
          bot_id: '01J0SEED0000000000000B0T01',
          lock_mode: 'curated',
          allowed_modes: ['cloud', 'profile'],
          default_cloud_model: 'cloud:openai/gpt-5',
          allowed_local_providers: ['lmstudio'],
          allow_local_byok: true,
          allow_custom_profile_text: true,
          max_reasoning_effort: 'medium',
          max_cost_tier: 'standard',
          version: 7,
          updated_at: '2026-12-10T14:00:00Z',
        },
      ],
    };

    renderModelProfiles({
      initialTab: 'governance',
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/model-profiles') {
          return jsonResponse({ items: SAMPLE_PROFILES });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/models/catalog') {
          return jsonResponse(SAMPLE_CATALOG);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy') {
          return jsonResponse(richBundle);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy/effective') {
          return jsonResponse(SAMPLE_EFFECTIVE_POLICY);
        }
        if (req.method === 'PUT' && url.pathname === '/api/v1/model-policy') {
          const body = (await req.json()) as Record<string, unknown>;
          putBodies.push(body);
          return jsonResponse({
            id: 'pol-saved',
            ...body,
            version: Number(body.version ?? 0) + 1,
            updated_at: '2026-12-10T15:10:00Z',
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('policy-default-cloud-model-input')).toHaveValue(
        'cloud:anthropic/claude-sonnet-4-5',
      );
    });

    // Rejects default_cloud_model missing cloud: prefix client-side
    const cloudModelInput = screen.getByTestId('policy-default-cloud-model-input');
    await user.clear(cloudModelInput);
    await user.type(cloudModelInput, 'anthropic/claude-sonnet-4-5');
    await user.click(screen.getByTestId('policy-save'));
    expect(screen.getByTestId('model-profiles-notice')).toHaveTextContent("'cloud:' prefix");
    expect(putBodies).toHaveLength(0);

    // Restore valid cloud: ref and save default policy -> preserves allowed_local_providers, compatible allowed_modes, and default version
    await user.clear(cloudModelInput);
    await user.type(cloudModelInput, 'cloud:anthropic/claude-sonnet-4-5');
    await user.click(screen.getByTestId('policy-save'));
    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0]).toMatchObject({
      lock_mode: 'curated',
      allowed_modes: ['cloud', 'profile'],
      default_cloud_model: 'cloud:anthropic/claude-sonnet-4-5',
      allowed_local_providers: ['ollama'],
      version: 4,
    });

    // Saving an existing bot override hydrates drafts from targetExisting and obeys cloud_auto_only 422 rules
    await user.type(screen.getByTestId('policy-override-bot-input'), '01J0SEED0000000000000B0T01');
    await waitFor(() => {
      expect(screen.getByTestId('policy-default-cloud-model-input')).toHaveValue(
        'cloud:openai/gpt-5',
      );
    });
    await user.selectOptions(screen.getByTestId('policy-lock-mode-pick'), 'cloud_auto_only');
    await user.click(screen.getByTestId('policy-save'));
    await waitFor(() => expect(putBodies).toHaveLength(2));
    expect(putBodies[1]).toMatchObject({
      bot_id: '01J0SEED0000000000000B0T01',
      lock_mode: 'cloud_auto_only',
      allowed_modes: ['cloud'],
      default_cloud_model: 'cloud:openai/gpt-5',
      allowed_local_providers: ['lmstudio'],
      allow_local_byok: false,
      allow_custom_profile_text: false,
      version: 7,
    });
    expect(putBodies[1]?.locked_profile_id).toBeUndefined();

    // Creating a brand-new override resets drafts to empty (never leaking defaultPolicy fields) and serializes directly
    await user.type(screen.getByTestId('policy-override-bot-input'), '01J0NEWBOT0000000000000002');
    await waitFor(() => {
      expect(screen.getByTestId('policy-default-cloud-model-input')).toHaveValue('');
      expect(screen.getByTestId('policy-cloud-allowlist-input')).toHaveValue('');
    });
    await user.click(screen.getByTestId('policy-save'));
    await waitFor(() => expect(putBodies).toHaveLength(3));
    expect(putBodies[2]).toMatchObject({
      bot_id: '01J0NEWBOT0000000000000002',
      lock_mode: 'unrestricted',
      allowed_modes: ['cloud', 'profile', 'manual'],
    });
    expect(putBodies[2]?.default_cloud_model).toBeUndefined();
    expect(putBodies[2]?.version).toBe(0);
  });

  it('AC9: preserves user-entered governance restrictions across override target keystrokes and background refetches', async () => {
    const user = userEvent.setup();
    const putBodies: Array<Record<string, unknown>> = [];
    let policyFetchCount = 0;
    let serverDefaultVersion = 1;
    let serverViewerVersion = 3;
    let concurrentRaceBotOverride: {
      id: string;
      bot_id: string;
      lock_mode: 'curated';
      allowed_modes: Array<'cloud' | 'profile'>;
      default_cloud_model: string;
      allowed_cloud_models: string[];
      allow_local_byok: boolean;
      allow_custom_profile_text: boolean;
      max_reasoning_effort: 'medium';
      max_cost_tier: 'standard';
      version: number;
      updated_at: string;
    } | null = null;
    const listenerRef: { current: ((ev: ModelGovernanceLiveEvent) => void) | null } = {
      current: null,
    };

    const makeViewerOverride = () => ({
      id: 'pol-role-viewer',
      role_name: 'viewer',
      lock_mode: 'curated' as const,
      allowed_modes: ['cloud', 'profile'] as Array<'cloud' | 'profile'>,
      default_cloud_model: 'cloud:anthropic/claude-haiku-4-5',
      allowed_cloud_models: ['cloud:anthropic/claude-haiku-4-5'],
      allow_local_byok: false,
      allow_custom_profile_text: false,
      max_reasoning_effort: 'low' as const,
      max_cost_tier: 'economy' as const,
      version: serverViewerVersion,
      updated_at: `2026-12-10T14:0${serverViewerVersion}:00Z`,
    });

    renderModelProfiles({
      initialTab: 'governance',
      subscribeToEvents: (listener) => {
        listenerRef.current = listener;
        return () => {
          listenerRef.current = null;
        };
      },
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/model-profiles') {
          return jsonResponse({ items: SAMPLE_PROFILES });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/models/catalog') {
          return jsonResponse(SAMPLE_CATALOG);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy') {
          policyFetchCount += 1;
          const items = [
            {
              ...SAMPLE_POLICY_BUNDLE.default_policy!,
              version: serverDefaultVersion,
              updated_at: `2026-12-10T14:0${serverDefaultVersion}:00Z`,
            },
            makeViewerOverride(),
            ...(concurrentRaceBotOverride ? [concurrentRaceBotOverride] : []),
          ];
          return jsonResponse({
            default_policy: {
              ...SAMPLE_POLICY_BUNDLE.default_policy!,
              version: serverDefaultVersion,
              updated_at: `2026-12-10T14:0${serverDefaultVersion}:00Z`,
            },
            items,
          });
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/model-policy/effective') {
          return jsonResponse(SAMPLE_EFFECTIVE_POLICY);
        }
        if (req.method === 'PUT' && url.pathname === '/api/v1/model-policy') {
          const body = (await req.json()) as Record<string, unknown>;
          putBodies.push(body);
          if (!body.bot_id && !body.role_name && body.version !== serverDefaultVersion) {
            return jsonResponse(
              { detail: `Policy version conflict: expected v${serverDefaultVersion}.` },
              409,
            );
          }
          if (
            body.bot_id === '01J0RACEBOT000000000000001' &&
            concurrentRaceBotOverride &&
            body.version !== concurrentRaceBotOverride.version
          ) {
            return jsonResponse(
              {
                detail: `Bot override conflict: expected v${concurrentRaceBotOverride.version}.`,
              },
              409,
            );
          }
          if (body.role_name === 'viewer' && !body.bot_id && body.version !== serverViewerVersion) {
            return jsonResponse(
              { detail: `Viewer override conflict: expected v${serverViewerVersion}.` },
              409,
            );
          }
          return jsonResponse({
            id: 'pol-new-ov',
            ...body,
            version: Number(body.version ?? 0) + 1,
            updated_at: '2026-12-10T15:30:00Z',
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('policy-lock-mode-pick')).toBeInTheDocument();
    });

    // 1) Dirty draft on default policy (hydrated from v1): background refetch advances server to v2.
    // Draft values survive AND saving still sends hydrated base version: 1 so server returns 409.
    await user.selectOptions(screen.getByTestId('policy-lock-mode-pick'), 'curated');
    await user.selectOptions(screen.getByTestId('policy-max-cost-select'), 'economy');

    const beforeRefetch = policyFetchCount;
    serverDefaultVersion = 2;
    listenerRef.current?.({
      account_id: 'acme',
      device_id: 'dev1',
      seq: 77,
      fence: 1,
      at: '2026-12-10T14:09:00Z',
      type: 'model.policy.changed',
      data: {
        policy_id: 'pol-default',
        lock_mode: 'unrestricted',
        version: 2,
        op: 'upserted',
      },
    });
    await waitFor(() => expect(policyFetchCount).toBeGreaterThan(beforeRefetch));

    expect(screen.getByTestId('policy-lock-mode-pick')).toHaveValue('curated');
    expect(screen.getByTestId('policy-max-cost-select')).toHaveValue('economy');

    await user.click(screen.getByTestId('policy-save'));
    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0]).toMatchObject({
      lock_mode: 'curated',
      max_cost_tier: 'economy',
      version: 1,
    });
    await waitFor(() => {
      expect(screen.getByTestId('model-version-conflict')).toHaveTextContent(
        'Policy version conflict: expected v2.',
      );
    });

    // Reload latest clears dirty state and hydrates v2 cleanly
    await user.click(screen.getByRole('button', { name: 'Reload latest' }));
    await waitFor(() => {
      expect(screen.getByTestId('policy-lock-mode-pick')).toHaveValue('unrestricted');
    });

    // 2) Configure strict restrictions BEFORE typing a new override target — restrictions survive keystrokes
    // and brand-new scope unconditionally asserts version: 0 for server optimistic concurrency.
    await user.selectOptions(screen.getByTestId('policy-lock-mode-pick'), 'cloud_auto_only');
    await user.selectOptions(screen.getByTestId('policy-max-effort-select'), 'low');
    await user.selectOptions(screen.getByTestId('policy-max-cost-select'), 'economy');
    await user.type(
      screen.getByTestId('policy-default-cloud-model-input'),
      'cloud:openai/gpt-5-mini',
    );
    await user.type(
      screen.getByTestId('policy-cloud-allowlist-input'),
      'cloud:openai/gpt-5-mini',
    );

    await user.type(screen.getByTestId('policy-override-bot-input'), '01J0CUSTOMBOT0000000000099');
    await user.type(screen.getByTestId('policy-override-role-input'), 'member');

    expect(screen.getByTestId('policy-lock-mode-pick')).toHaveValue('cloud_auto_only');
    expect(screen.getByTestId('policy-max-effort-select')).toHaveValue('low');
    expect(screen.getByTestId('policy-max-cost-select')).toHaveValue('economy');
    expect(screen.getByTestId('policy-default-cloud-model-input')).toHaveValue(
      'cloud:openai/gpt-5-mini',
    );
    expect(screen.getByTestId('policy-cloud-allowlist-input')).toHaveValue(
      'cloud:openai/gpt-5-mini',
    );

    await user.click(screen.getByTestId('policy-save'));
    await waitFor(() => expect(putBodies).toHaveLength(2));
    expect(putBodies[1]).toMatchObject({
      bot_id: '01J0CUSTOMBOT0000000000099',
      role_name: 'member',
      lock_mode: 'cloud_auto_only',
      allowed_modes: ['cloud'],
      max_reasoning_effort: 'low',
      max_cost_tier: 'economy',
      default_cloud_model: 'cloud:openai/gpt-5-mini',
      allowed_cloud_models: ['cloud:openai/gpt-5-mini'],
      allow_local_byok: false,
      allow_custom_profile_text: false,
      version: 0,
    });

    // 3) Dirty draft + switching overrideBotIdDraft/overrideRoleDraft across a background refetch
    // must use the frozen bundle snapshot (never live refetched policyBundleQuery.data).
    await user.selectOptions(screen.getByTestId('policy-lock-mode-pick'), 'curated');
    const beforeRaceRefetch = policyFetchCount;
    serverViewerVersion = 4;
    concurrentRaceBotOverride = {
      id: 'pol-race-bot',
      bot_id: '01J0RACEBOT000000000000001',
      lock_mode: 'curated',
      allowed_modes: ['cloud', 'profile'],
      default_cloud_model: 'cloud:openai/gpt-5-mini',
      allowed_cloud_models: ['cloud:openai/gpt-5-mini'],
      allow_local_byok: false,
      allow_custom_profile_text: false,
      max_reasoning_effort: 'medium',
      max_cost_tier: 'standard',
      version: 1,
      updated_at: '2026-12-10T14:20:00Z',
    };
    listenerRef.current?.({
      account_id: 'acme',
      device_id: 'dev1',
      seq: 78,
      fence: 1,
      at: '2026-12-10T14:20:00Z',
      type: 'model.policy.changed',
      data: {
        policy_id: 'pol-race-bot',
        lock_mode: 'curated',
        version: 1,
        op: 'upserted',
      },
    });
    await waitFor(() => expect(policyFetchCount).toBeGreaterThan(beforeRaceRefetch));

    // Typing concurrently-created bot override while dirty sends version: 0 (not live v1) -> 409
    await user.type(screen.getByTestId('policy-override-bot-input'), '01J0RACEBOT000000000000001');
    await user.click(screen.getByTestId('policy-save'));
    await waitFor(() => expect(putBodies).toHaveLength(3));
    expect(putBodies[2]).toMatchObject({
      bot_id: '01J0RACEBOT000000000000001',
      lock_mode: 'curated',
      version: 0,
    });
    await waitFor(() => {
      expect(screen.getByTestId('model-version-conflict')).toHaveTextContent(
        'Bot override conflict: expected v1.',
      );
    });

    // Typing concurrently-updated viewer override while dirty sends frozen v3 (not live v4) -> 409
    await user.clear(screen.getByTestId('policy-override-bot-input'));
    await user.type(screen.getByTestId('policy-override-role-input'), 'viewer');
    await user.click(screen.getByTestId('policy-save'));
    await waitFor(() => expect(putBodies).toHaveLength(4));
    expect(putBodies[3]).toMatchObject({
      role_name: 'viewer',
      lock_mode: 'curated',
      version: 3,
    });
    await waitFor(() => {
      expect(screen.getByTestId('model-version-conflict')).toHaveTextContent(
        'Viewer override conflict: expected v4.',
      );
    });

    // Reload latest unfreezes snapshot to latest server bundle
    await user.click(screen.getByRole('button', { name: 'Reload latest' }));
    await waitFor(() => {
      expect(screen.queryByTestId('model-version-conflict')).not.toBeInTheDocument();
    });

    // 4) Explicit scope switch via Edit button loads that override's persisted config
    await user.click(screen.getByTestId('policy-override-edit-pol-role-viewer'));
    expect(screen.getByTestId('policy-override-role-input')).toHaveValue('viewer');
    expect(screen.getByTestId('policy-lock-mode-pick')).toHaveValue('curated');
    expect(screen.getByTestId('policy-default-cloud-model-input')).toHaveValue(
      'cloud:anthropic/claude-haiku-4-5',
    );
  });
});
