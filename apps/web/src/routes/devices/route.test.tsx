import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import type { components } from '@hugo/api-client-ts';
import { WebAppShell } from '../../app/router';
import type { UiBuildInfo } from '../../lib/buildinfo';

type Device = components['schemas']['Device'];

const STUB_BUILD_INFO: UiBuildInfo = {
  version: '0.1.0.10.abc1234',
  baseVersion: '0.1.0',
  build: '10',
  commit: 'abc1234',
  shortHash: 'abc1234',
  buildDate: '2026-12-12T00:00:00Z',
};

const OWNER_PERMISSIONS = [
  'device:read',
  'device:write',
  'device:admin',
  'self:read',
  'self:write',
];

const VIEWER_PERMISSIONS = ['device:read', 'self:read', 'self:write'];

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

function renderDevices(options: {
  fetch: (input: Request) => Promise<Response>;
  permissions?: string[];
  email?: string;
}) {
  const history = createMemoryHistory({ initialEntries: ['/devices'] });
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

describe('WEB-DEVICES (S16) /devices', () => {
  it('AC1 & AC2: approves device link code (lists device as Linked) and revokes device (marks device Revoked)', async () => {
    const user = userEvent.setup();
    let devices: Device[] = [
      {
        id: 'dev_1',
        name: 'MacBook Pro',
        kind: 'desktop',
        version: '0.1.0.10.abc1234',
        token_class: 'interactive_app',
        last_seen_at: '2026-12-12T10:00:00Z',
        created_at: '2026-12-10T09:00:00Z',
      },
    ];
    const idempotencyKeys: string[] = [];
    let capturedApproveBody: Record<string, unknown> = {};

    renderDevices({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();

        if (url.pathname === '/api/v1/devices' && method === 'GET') {
          return jsonResponse({ items: devices });
        }
        if (url.pathname === '/api/v1/auth/reauth/requests' && method === 'GET') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/devices/link/approve' && method === 'POST') {
          idempotencyKeys.push(input.headers.get('Idempotency-Key') ?? '');
          const body = (await input.json()) as { user_code?: string; name?: string; kind?: string };
          capturedApproveBody = body;
          devices = [
            {
              id: 'dev_2',
              name: body.name || 'Work Laptop',
              kind: body.kind || 'desktop',
              version: '0.1.0.10.abc1234',
              token_class: 'interactive_app',
              created_at: '2026-12-12T12:00:00Z',
            },
            ...devices,
          ];
          return jsonResponse({
            status: 'approved',
            user_code: body.user_code ?? 'WXYZ-1234',
            account_id: 'acc_1',
            approved_by: 'usr_1',
            expires_at: '2026-12-12T12:15:00Z',
          });
        }
        if (url.pathname === '/api/v1/devices/dev_1/revoke' && method === 'POST') {
          idempotencyKeys.push(input.headers.get('Idempotency-Key') ?? '');
          devices = devices.map((d) =>
            d.id === 'dev_1' ? { ...d, revoked_at: '2026-12-12T12:05:00Z' } : d,
          );
          return jsonResponse(devices.find((d) => d.id === 'dev_1'));
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByTestId('screen-devices')).toBeInTheDocument();
    expect(await screen.findByText('MacBook Pro')).toBeInTheDocument();

    // AC1: Approve code -> device listed as Linked.
    await user.type(screen.getByTestId('device-approve-code'), 'wxyz1234');
    await user.type(screen.getByTestId('device-approve-name'), 'Work Laptop');
    await user.click(screen.getByTestId('device-approve'));

    expect(await screen.findByTestId('device-approved-notice')).toHaveTextContent(
      'Device linked (WXYZ-1234)',
    );
    // Default approval omits kind so the device-reported kind is preserved.
    expect(capturedApproveBody).not.toHaveProperty('kind');
    expect(await screen.findByText('Work Laptop')).toBeInTheDocument();
    const linkedRow = screen
      .getAllByTestId('device-row')
      .find((el) => el.getAttribute('data-device-id') === 'dev_2')!;
    expect(within(linkedRow).getByTestId('device-status-pill')).toHaveTextContent('Linked');

    // AC2: Revoke existing device -> device marked Revoked.
    const existingRow = () =>
      screen
        .getAllByTestId('device-row')
        .find((el) => el.getAttribute('data-device-id') === 'dev_1')!;
    await user.click(within(existingRow()).getByTestId('device-revoke'));

    await waitFor(() => {
      expect(within(existingRow()).getByTestId('device-status-pill')).toHaveTextContent('Revoked');
    });
    expect(within(existingRow()).queryByTestId('device-revoke')).not.toBeInTheDocument();

    expect(idempotencyKeys).toHaveLength(2);
    expect(idempotencyKeys[0]).toMatch(/^device-approve-/);
    expect(idempotencyKeys[1]).toMatch(/^device-revoke-/);
  });

  it('AC3: handles 403 error with retry, empty state, and offline state cleanly', async () => {
    const user = userEvent.setup();
    let calls = 0;

    renderDevices({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/auth/reauth/requests') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/devices') {
          calls += 1;
          if (calls === 1) {
            return jsonResponse(
              { title: 'Forbidden', status: 403, code: 'forbidden', detail: 'Device list denied' },
              403,
            );
          }
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    const retryBtn = await screen.findByTestId('devices-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);

    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC4: hides approve and revoke actions for viewer@acme.test and forbids callers lacking device:read', async () => {
    const { unmount } = renderDevices({
      email: 'viewer@acme.test',
      permissions: VIEWER_PERMISSIONS,
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/devices') {
          return jsonResponse({
            items: [
              {
                id: 'dev_ro',
                name: 'Shared Server',
                kind: 'server',
                version: '0.1.0.10.abc1234',
              },
            ],
          });
        }
        if (url.pathname === '/api/v1/auth/reauth/requests') {
          return jsonResponse({ items: [] });
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByText('Shared Server')).toBeInTheDocument();
    expect(screen.queryByTestId('device-approve')).not.toBeInTheDocument();
    expect(screen.queryByTestId('device-revoke')).not.toBeInTheDocument();
    unmount();

    renderDevices({
      email: 'viewer@acme.test',
      permissions: ['self:read'],
      fetch: async () => jsonResponse({ items: [] }),
    });
    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
  });

  it('AC6: renders loading state and explicit text status labels including reauth_required', async () => {
    let resolveDevices!: (resp: Response) => void;
    const pending = new Promise<Response>((resolve) => {
      resolveDevices = resolve;
    });

    renderDevices({
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/auth/reauth/requests') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/devices') {
          return pending;
        }
        return jsonResponse({}, 404);
      },
    });

    await waitFor(() => {
      expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    });
    resolveDevices(
      jsonResponse({
        items: [
          {
            id: 'dev_reauth',
            name: 'Companion Box',
            kind: 'companion',
            version: '0.1.0.10.abc1234',
            token_class: 'companion_daemon',
            reauth_required: true,
          },
        ],
      }),
    );
    expect(await screen.findByTestId('device-status-pill')).toHaveTextContent('Re-auth required');
  });

  it('gates reauth requests and approve/deny controls on self:read and self:write rather than device:write', async () => {
    const user = userEvent.setup();
    let reauthGetCalls = 0;
    let reauthApproved = false;

    const { unmount } = renderDevices({
      email: 'viewer@acme.test',
      permissions: ['device:read', 'self:read', 'self:write'],
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        const method = input.method.toUpperCase();
        if (url.pathname === '/api/v1/devices' && method === 'GET') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/auth/reauth/requests' && method === 'GET') {
          reauthGetCalls += 1;
          return jsonResponse({
            items: reauthApproved
              ? []
              : [
                  {
                    id: 'reauth_1',
                    device_id: 'dev_1',
                    device_name: 'MacBook Pro',
                    status: 'pending',
                    expires_at: '2026-12-12T13:00:00Z',
                  },
                ],
          });
        }
        if (url.pathname === '/api/v1/auth/reauth/requests/reauth_1/approve' && method === 'POST') {
          reauthApproved = true;
          return jsonResponse({ status: 'approved' });
        }
        return jsonResponse({}, 404);
      },
    });

    // Viewer with self:write (no device:write) still sees and can approve their own reauth request.
    expect(await screen.findByTestId('devices-reauth-card')).toBeInTheDocument();
    expect(screen.queryByTestId('device-approve')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('reauth-approve'));
    await waitFor(() => {
      expect(screen.queryByTestId('devices-reauth-card')).not.toBeInTheDocument();
    });
    expect(reauthGetCalls).toBeGreaterThanOrEqual(1);
    unmount();

    // Caller with device:read + device:write but lacking self:read never fetches reauth requests.
    let unauthorizedReauthCalls = 0;
    renderDevices({
      permissions: ['device:read', 'device:write'],
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/devices') {
          return jsonResponse({ items: [] });
        }
        if (url.pathname === '/api/v1/auth/reauth/requests') {
          unauthorizedReauthCalls += 1;
          return jsonResponse({ items: [] }, 403);
        }
        return jsonResponse({}, 404);
      },
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    expect(unauthorizedReauthCalls).toBe(0);
  });
});
