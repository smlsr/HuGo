import { describe, expect, it, vi, afterEach } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createApiClient } from '@hugo/api-client-ts';
import { createMemoryHistory } from '@tanstack/react-router';
import { ApiClientProvider } from '../../app/api';
import { AuthProvider, createAuthController } from '../../app/auth';
import { WebAppShell } from '../../app/router';
import { StorageScreen } from './route';
import type { StorageObject, StorageSummary } from './queries';

const SAMPLE_SUMMARY: StorageSummary = {
  device_id: 'dev-macbook-01',
  default_tier: 'cloud',
  cache_cap_bytes: 10 * 1024 * 1024 * 1024,
  total_bytes: 4 * 1024 * 1024 * 1024,
  local_cache_bytes: 3 * 1024 * 1024 * 1024,
  pinned_bytes: 512 * 1024 * 1024,
  evictable_bytes: 2 * 1024 * 1024 * 1024,
  protect_auth_profiles: true,
  categories: [
    {
      category: 'artifacts',
      object_count: 2,
      total_bytes: 1024 * 1024 * 1024,
      pinned_bytes: 512 * 1024 * 1024,
      evictable_bytes: 512 * 1024 * 1024,
    },
    {
      category: 'recordings',
      object_count: 1,
      total_bytes: 2 * 1024 * 1024 * 1024,
      pinned_bytes: 0,
      evictable_bytes: 2 * 1024 * 1024 * 1024,
    },
  ],
  updated_at: '2026-12-10T14:00:00Z',
};

const SAMPLE_OBJECTS: StorageObject[] = [
  {
    id: 'obj-1',
    device_id: 'dev-macbook-01',
    blob_sha: 'sha256-artifact-aaa111',
    category: 'artifacts',
    tier: 'cloud',
    size_bytes: 512 * 1024 * 1024,
    pinned: false,
    cloud_synced: true,
    last_accessed_at: '2026-12-10T13:00:00Z',
  },
  {
    id: 'obj-2',
    device_id: 'dev-macbook-01',
    blob_sha: 'sha256-recording-bbb222',
    category: 'recordings',
    tier: 'cloud',
    size_bytes: 1024 * 1024 * 1024,
    pinned: true,
    cloud_synced: true,
    last_accessed_at: '2026-12-10T12:00:00Z',
  },
];

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function renderStorage({
  fetchImpl,
  permissions = ['storage:read', 'storage:write', 'storage:admin'],
}: {
  fetchImpl: (input: Request) => Promise<Response>;
  permissions?: readonly string[];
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
          <StorageScreen />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('S36 Storage & Local Cache Manager (CAP-CACHE-WEB)', () => {
  it('AC1: renders loading, empty, error, ready, and offline states', async () => {
    let resolvePending!: (value: Response) => void;
    const pendingPromise = new Promise<Response>((resolve) => {
      resolvePending = resolve;
    });
    const first = renderStorage({
      fetchImpl: (req) => {
        if (new URL(req.url).pathname === '/api/v1/storage/summary') {
          return pendingPromise;
        }
        return Promise.resolve(jsonResponse({ items: [] }));
      },
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    resolvePending(
      jsonResponse({
        ...SAMPLE_SUMMARY,
        total_bytes: 0,
        local_cache_bytes: 0,
        categories: [],
      }),
    );
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    first.unmount();

    const errView = renderStorage({
      fetchImpl: async () => jsonResponse({ detail: 'Storage service unavailable' }, 503),
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errView.unmount();

    vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false);
    const offlineView = renderStorage({
      fetchImpl: async (req) => {
        if (new URL(req.url).pathname === '/api/v1/storage/summary') {
          return jsonResponse(SAMPLE_SUMMARY);
        }
        return jsonResponse({ items: SAMPLE_OBJECTS });
      },
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
    offlineView.unmount();
  });

  it('AC2: exercises tier selector, quota cap save, category filter, pin toggle, and safe Clear Cache', async () => {
    const user = userEvent.setup();
    let policySaved = false;
    let pinnedSha = '';
    const clearPayloads: Array<{ categories?: string[] }> = [];

    renderStorage({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/storage/summary') {
          return jsonResponse(SAMPLE_SUMMARY);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/storage/objects') {
          const cat = url.searchParams.get('category');
          const filtered = cat
            ? SAMPLE_OBJECTS.filter((item) => item.category === cat)
            : SAMPLE_OBJECTS;
          return jsonResponse({ items: filtered });
        }
        if (req.method === 'PUT' && url.pathname === '/api/v1/storage/policy') {
          policySaved = true;
          const payload = (await req.json()) as {
            device_id: string;
            default_tier: 'cloud' | 'host';
            cache_cap_bytes: number;
          };
          return jsonResponse({
            id: 'pol-1',
            device_id: payload.device_id,
            default_tier: payload.default_tier,
            cache_cap_bytes: payload.cache_cap_bytes,
            eviction_policy: 'lru_unpinned',
            protect_auth_profiles: true,
            updated_at: '2026-12-10T14:10:00Z',
          });
        }
        if (req.method === 'POST' && url.pathname.endsWith('/pin')) {
          pinnedSha = url.pathname.split('/')[5] ?? '';
          return jsonResponse({ ...SAMPLE_OBJECTS[0], pinned: true });
        }
        if (req.method === 'POST' && url.pathname === '/api/v1/storage/cache/clear') {
          const body = (await req.json()) as { categories?: string[] };
          clearPayloads.push(body);
          return jsonResponse({
            device_id: SAMPLE_SUMMARY.device_id,
            evicted_count: 3,
            freed_bytes: 512 * 1024 * 1024,
            remaining_bytes: 1024 * 1024 * 1024,
            skipped_pinned: 1,
            skipped_unsynced: 0,
            protected_auth_profiles_kept: true,
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('storage-quota-card')).toBeInTheDocument();
    });

    // Protected auth profiles banner is always visible
    expect(screen.getByTestId('storage-auth-profiles-protected')).toHaveTextContent(
      'Protected · Never Evicted',
    );

    // Update tier and cache cap, then save
    await user.selectOptions(screen.getByTestId('storage-tier-default-select'), 'host');
    const capInput = screen.getByTestId('storage-cache-cap-input');
    await user.clear(capInput);
    await user.type(capInput, '20');
    await user.click(screen.getByTestId('storage-cache-save-btn'));
    await waitFor(() => expect(policySaved).toBe(true));

    // Pin an unpinned object
    await user.click(screen.getByTestId('storage-object-pin-sha256-artifact-aaa111'));
    await waitFor(() => expect(pinnedSha).toBe('sha256-artifact-aaa111'));

    // Filter by category and clear that single category
    await user.click(screen.getByTestId('storage-category-filter-artifacts'));
    await waitFor(() => {
      expect(screen.getByTestId('storage-clear-category')).toBeInTheDocument();
    });
    await user.click(screen.getByTestId('storage-clear-category'));
    await user.click(screen.getByTestId('storage-clear-confirm'));
    await waitFor(() => expect(clearPayloads.length).toBe(1));
    expect(clearPayloads[0]?.categories).toEqual(['artifacts']);

    // Clear all safe categories — browser_auth_profiles is never included
    await user.click(screen.getByTestId('storage-clear-cache-btn'));
    await user.click(screen.getByTestId('storage-clear-confirm'));
    await waitFor(() => expect(clearPayloads.length).toBe(2));
    expect(clearPayloads[1]?.categories).toBeUndefined();
    expect(screen.getByTestId('storage-clear-result')).toHaveTextContent('Auth profiles preserved');
  });

  it('AC3: gates policy save by storage:admin and pin/clear by storage:write', async () => {
    renderStorage({
      permissions: ['storage:read'],
      fetchImpl: async (req) => {
        if (new URL(req.url).pathname === '/api/v1/storage/summary') {
          return jsonResponse(SAMPLE_SUMMARY);
        }
        return jsonResponse({ items: SAMPLE_OBJECTS });
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('storage-quota-card')).toBeInTheDocument();
    });

    expect(screen.queryByTestId('storage-cache-save-btn')).not.toBeInTheDocument();
    expect(screen.queryByTestId('storage-clear-cache-btn')).not.toBeInTheDocument();
    expect(screen.queryByTestId('storage-object-pin-sha256-artifact-aaa111')).not.toBeInTheDocument();
    expect(screen.getByTestId('storage-tier-default-select')).toBeDisabled();
    expect(screen.getByTestId('storage-cache-cap-input')).toBeDisabled();
  });

  it('AC4: mounts cleanly at /storage inside WebAppShell with nav-storage link', async () => {
    const apiClient = createApiClient({
      baseUrl: 'http://localhost',
      fetch: async (req) => {
        const path = new URL(req.url).pathname;
        if (path === '/api/v1/storage/summary') return jsonResponse(SAMPLE_SUMMARY);
        if (path === '/api/v1/storage/objects') return jsonResponse({ items: SAMPLE_OBJECTS });
        return jsonResponse({ status: 'ok', version: '0.1.0', services: [] });
      },
    });
    const auth = createAuthController({
      initialState: {
        status: 'authenticated',
        user: {
          id: 'u1',
          email: 'solo@individual.test',
          accountId: 'personal_u1',
          accountKind: 'personal',
        },
        permissions: new Set(['storage:read', 'storage:write', 'storage:admin']),
        permissionsLoaded: true,
      },
    });
    render(
      <WebAppShell
        apiClient={apiClient}
        authController={auth}
        history={createMemoryHistory({ initialEntries: ['/storage'] })}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId('screen-storage')).toBeInTheDocument();
      expect(screen.getByTestId('nav-storage')).toBeInTheDocument();
    });
  });

  it('AC5: scopes objects/pin by device_id, treats 6 zero-count categories as empty, and allows fractional GB cap', async () => {
    const user = userEvent.setup();
    const seenObjectDeviceIds: Array<string | null> = [];
    const pinBodies: Array<{ device_id?: string }> = [];
    let savedCapBytes = 0;

    // 6 zero-count categories (clean device / post-clear) keep policy + protected banner interactive with inline empty states
    const emptyView = renderStorage({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (url.pathname === '/api/v1/storage/summary') {
          return jsonResponse({
            ...SAMPLE_SUMMARY,
            total_bytes: 0,
            local_cache_bytes: 0,
            pinned_bytes: 0,
            evictable_bytes: 0,
            categories: [
              'artifacts',
              'recordings',
              'memory',
              'research',
              'logs',
              'browser_auth_profiles',
            ].map((category) => ({
              category,
              object_count: 0,
              total_bytes: 0,
              pinned_bytes: 0,
              evictable_bytes: 0,
            })),
          });
        }
        return jsonResponse({ items: [] });
      },
    });
    await waitFor(() => {
      expect(screen.getByTestId('storage-policy-card')).toBeInTheDocument();
      expect(screen.getByTestId('storage-auth-profiles-protected')).toBeInTheDocument();
      expect(screen.getByTestId('storage-categories-empty')).toBeInTheDocument();
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    expect(screen.getByTestId('storage-cache-save-btn')).toBeEnabled();
    emptyView.unmount();

    // Device-scoped objects + pin body + fractional GB cache cap
    renderStorage({
      fetchImpl: async (req) => {
        const url = new URL(req.url);
        if (req.method === 'GET' && url.pathname === '/api/v1/storage/summary') {
          return jsonResponse(SAMPLE_SUMMARY);
        }
        if (req.method === 'GET' && url.pathname === '/api/v1/storage/objects') {
          seenObjectDeviceIds.push(url.searchParams.get('device_id'));
          return jsonResponse({ items: SAMPLE_OBJECTS });
        }
        if (req.method === 'POST' && url.pathname.endsWith('/pin')) {
          pinBodies.push((await req.json()) as { device_id?: string });
          return jsonResponse({ ...SAMPLE_OBJECTS[0], pinned: true });
        }
        if (req.method === 'PUT' && url.pathname === '/api/v1/storage/policy') {
          const payload = (await req.json()) as {
            device_id: string;
            default_tier: 'cloud' | 'host';
            cache_cap_bytes: number;
          };
          savedCapBytes = payload.cache_cap_bytes;
          return jsonResponse({
            id: 'pol-1',
            device_id: payload.device_id,
            default_tier: payload.default_tier,
            cache_cap_bytes: payload.cache_cap_bytes,
            eviction_policy: 'lru_unpinned',
            protect_auth_profiles: true,
            updated_at: '2026-12-10T14:10:00Z',
          });
        }
        return jsonResponse({ detail: 'not found' }, 404);
      },
    });

    await waitFor(() => {
      expect(screen.getByTestId('storage-object-pin-sha256-artifact-aaa111')).toBeInTheDocument();
    });
    expect(seenObjectDeviceIds).toContain('dev-macbook-01');

    await user.click(screen.getByTestId('storage-object-pin-sha256-artifact-aaa111'));
    await waitFor(() => expect(pinBodies.length).toBe(1));
    expect(pinBodies[0]).toEqual({ device_id: 'dev-macbook-01' });

    const capInput = screen.getByTestId('storage-cache-cap-input');
    expect(capInput).toHaveAttribute('step', 'any');
    expect(capInput).toHaveAttribute('min', '0.01');
    await user.clear(capInput);
    await user.type(capInput, '0.5');
    await user.click(screen.getByTestId('storage-cache-save-btn'));
    await waitFor(() => expect(savedCapBytes).toBe(Math.round(0.5 * 1024 * 1024 * 1024)));
  });
});
