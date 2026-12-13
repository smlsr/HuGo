import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import { WebAppShell } from '../../app/router';
import type { UiBuildInfo } from '../../lib/buildinfo';

const STUB_BUILD_INFO: UiBuildInfo = {
  version: '0.1.0.10.abc1234',
  baseVersion: '0.1.0',
  build: '10',
  commit: 'abc1234',
  shortHash: 'abc1234',
  buildDate: '2026-12-12T00:00:00Z',
};

const OWNER_PERMISSIONS = ['device:read', 'device:write', 'device:admin', 'self:read', 'self:write'];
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

function renderDeviceLink(options: {
  initialPath?: string;
  fetch: (input: Request) => Promise<Response>;
  permissions?: string[];
  email?: string;
}) {
  const history = createMemoryHistory({ initialEntries: [options.initialPath ?? '/link'] });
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

describe('WEB-DEVICE-LINK (S30) /link', () => {
  it('AC1: submits link-code-submit (including ?code= prefill) and displays Device linked message', async () => {
    const user = userEvent.setup();
    let capturedIdempotency = '';
    let capturedBody: Record<string, unknown> = {};

    renderDeviceLink({
      initialPath: '/link?code=abcd5678',
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/devices/link/approve' && input.method === 'POST') {
          capturedIdempotency = input.headers.get('Idempotency-Key') ?? '';
          capturedBody = (await input.json()) as Record<string, unknown>;
          return jsonResponse({
            status: 'approved',
            user_code: 'ABCD-5678',
            account_id: 'acc_1',
            approved_by: 'usr_1',
            expires_at: '2026-12-12T13:00:00Z',
          });
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByTestId('screen-link')).toBeInTheDocument();
    const codeInput = await screen.findByTestId('link-code-input');
    expect(codeInput).toHaveValue('ABCD-5678');

    await user.type(screen.getByTestId('link-device-name'), 'Studio Desktop');
    await user.click(screen.getByTestId('link-code-submit'));

    const successCard = await screen.findByTestId('link-success');
    expect(successCard).toHaveTextContent('Device linked');
    expect(successCard).toHaveTextContent('ABCD-5678');
    expect(capturedIdempotency).toMatch(/^link-approve-/);
    expect(capturedBody.user_code).toBe('ABCD-5678');
    expect(capturedBody.name).toBe('Studio Desktop');
    expect(capturedBody).not.toHaveProperty('kind');
  });

  it('AC2: renders empty hint when no code, 403 error with retry, and offline state cleanly', async () => {
    const user = userEvent.setup();

    renderDeviceLink({
      initialPath: '/link',
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/devices/link/approve') {
          return jsonResponse(
            { title: 'Forbidden', status: 403, code: 'forbidden', detail: 'Linking disabled' },
            403,
          );
        }
        return jsonResponse({}, 404);
      },
    });

    expect(await screen.findByTestId('link-empty-hint')).toBeInTheDocument();
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();

    await user.type(screen.getByTestId('link-code-input'), 'ZZZZ-9999');
    await user.click(screen.getByTestId('link-code-submit'));

    const retryBtn = await screen.findByTestId('link-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    await user.click(retryBtn);

    expect(await screen.findByTestId('link-code-submit')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    });
  });

  it('AC3: hides link-code-submit and displays shell-forbidden for viewer@acme.test', async () => {
    renderDeviceLink({
      email: 'viewer@acme.test',
      permissions: VIEWER_PERMISSIONS,
      fetch: async () => jsonResponse({}, 404),
    });

    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('link-code-submit')).not.toBeInTheDocument();
  });

  it('AC5: renders visible text status badge, sends explicit kind only when selected, and allows resetting to link another device', async () => {
    const user = userEvent.setup();
    let capturedBody: Record<string, unknown> = {};
    renderDeviceLink({
      initialPath: '/link?code=1234-5678',
      fetch: async (input) => {
        const url = new URL(input.url, 'http://localhost');
        if (url.pathname === '/api/v1/devices/link/approve') {
          capturedBody = (await input.json()) as Record<string, unknown>;
          return jsonResponse({
            status: 'approved',
            user_code: '1234-5678',
            account_id: 'acc_1',
            approved_by: 'usr_1',
            expires_at: '2026-12-12T13:00:00Z',
          });
        }
        return jsonResponse({}, 404);
      },
    });

    await user.selectOptions(await screen.findByTestId('link-device-kind'), 'companion');
    await user.click(screen.getByTestId('link-code-submit'));
    expect(await screen.findByTestId('link-success')).toHaveTextContent('Linked');
    expect(capturedBody.kind).toBe('companion');
    await user.click(screen.getByTestId('link-another'));
    expect(await screen.findByTestId('link-code-input')).toHaveValue('');
    expect(screen.getByTestId('link-device-kind')).toHaveValue('');
  });
});
