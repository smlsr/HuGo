import { QueryClient, QueryClientProvider, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  AuthProvider,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  toPermissionSet,
  type PermissionCheck,
} from '../../app';
import { AuditRoute, type AuditEvent, type AuditExportResult } from './index';

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'audit', act: 'read' },
  { obj: 'self', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'bot', act: 'read' },
  { obj: 'self', act: 'read' },
];

const SAMPLE_EVENTS: AuditEvent[] = [
  {
    id: '01J000000000000000000000A1',
    at: '2026-12-12T18:00:00Z',
    actor: 'owner@acme.test',
    bot_id: '01J000000000000000000000B1',
    action: 'policy.rule.update',
    kind: 'policy',
    target: 'rule:default-deny',
    rule_id: 'rule-001',
    outcome: 'allow',
    hash: '9f8e7d6c5b4a3210987654321',
  },
  {
    id: '01J000000000000000000000A2',
    at: '2026-12-12T18:05:00Z',
    actor: 'bot:atlas',
    bot_id: '01J000000000000000000000B1',
    action: 'tool.shell.exec',
    kind: 'tool',
    target: '/etc/passwd',
    rule_id: 'rule-block-sensitive',
    outcome: 'deny',
    hash: '1a2b3c4d5e6f7890abcdef123',
  },
];

function renderAudit(opts: {
  permissions?: readonly PermissionCheck[];
  fetchImpl: typeof fetch;
  onDownload?: (result: AuditExportResult) => void;
  forcedState?: 'loading' | 'empty' | 'error' | 'ready' | 'offline';
  initialScope?: 'org' | 'platform';
}) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-token' });
  const { client } = createHugoApiClient({
    baseUrl: 'http://localhost',
    tokenStore,
    fetch: opts.fetchImpl,
  });
  const auth = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        name: 'Acme Owner',
        accountId: 'acct_acme',
      },
      permissions: toPermissionSet(opts.permissions ?? OWNER_PERMS),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider client={client}>
        <AuthProvider controller={auth}>
          <AuditRoute
            forcedState={opts.forcedState}
            onDownload={opts.onDownload}
            initialScope={opts.initialScope}
          />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
});

describe('WEB-AUDIT (S20: Activity and audit)', () => {
  it('AC1: Given seeded owner@acme.test on /audit, when audit-filter is activated, then rows are filtered', async () => {
    const user = userEvent.setup();
    const requestedUrls: string[] = [];

    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      requestedUrls.push(url.toString());
      if (url.pathname === '/api/v1/audit/events') {
        const outcome = url.searchParams.get('outcome');
        const actor = url.searchParams.get('actor');
        const filtered = SAMPLE_EVENTS.filter((ev) => {
          if (outcome && ev.outcome !== outcome) return false;
          if (actor && ev.actor !== actor) return false;
          return true;
        });
        return new Response(JSON.stringify({ items: filtered }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderAudit({ fetchImpl });

    expect(await screen.findByTestId('audit-row-01J000000000000000000000A1')).toBeInTheDocument();
    expect(screen.getByTestId('audit-row-01J000000000000000000000A2')).toBeInTheDocument();

    await user.selectOptions(screen.getByTestId('audit-filter-outcome'), 'deny');
    await user.type(screen.getByTestId('audit-filter-actor'), 'bot:atlas');
    await user.click(screen.getByTestId('audit-filter'));

    await waitFor(() => {
      expect(screen.queryByTestId('audit-row-01J000000000000000000000A1')).not.toBeInTheDocument();
      expect(screen.getByTestId('audit-row-01J000000000000000000000A2')).toBeInTheDocument();
    });

    expect(requestedUrls.some((u) => u.includes('outcome=deny') && u.includes('actor=bot%3Aatlas'))).toBe(true);
    expect(screen.getByTestId('audit-status-pill')).toHaveTextContent('1 event');
  });

  it('AC2: Given /audit, when audit-export is activated, then CSV downloads with active filters', async () => {
    const user = userEvent.setup();
    const downloads: AuditExportResult[] = [];
    const csvPayload =
      'id,at,actor,action,outcome\n01J000000000000000000000A1,2026-12-12T18:00:00Z,owner@acme.test,policy.rule.update,allow\n';

    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/audit/events') {
        return new Response(JSON.stringify({ items: SAMPLE_EVENTS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/audit/export') {
        expect(url.searchParams.get('format')).toBe('csv');
        return new Response(csvPayload, {
          status: 200,
          headers: {
            'Content-Type': 'text/csv',
            'Content-Disposition': 'attachment; filename="acme-audit.csv"',
          },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderAudit({ fetchImpl, onDownload: (r) => downloads.push(r) });

    expect(await screen.findByTestId('audit-events-table')).toBeInTheDocument();
    await user.click(screen.getByTestId('audit-export'));

    expect(await screen.findByTestId('audit-export-notice')).toHaveTextContent('acme-audit.csv');
    expect(downloads).toHaveLength(1);
    expect(downloads[0]?.format).toBe('csv');
    expect(downloads[0]?.rowCount).toBe(1);
    expect(downloads[0]?.body).toContain('policy.rule.update');
  });

  it('AC3: Given API answers 403 or client is offline, renders error/offline state with retry and no unhandled exception', async () => {
    const user = userEvent.setup();
    let attempt = 0;

    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = new URL(input instanceof Request ? input.url : String(input), 'http://localhost');
      if (url.pathname === '/api/v1/audit/events') {
        attempt += 1;
        if (attempt === 1) {
          return new Response(
            JSON.stringify({ title: 'Forbidden', detail: 'Audit scope denied', status: 403 }),
            { status: 403, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        return new Response(JSON.stringify({ items: SAMPLE_EVENTS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderAudit({ fetchImpl });

    const retryBtn = await screen.findByTestId('audit-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.getByText(/Audit scope denied/)).toBeInTheDocument();

    await user.click(retryBtn);
    expect(await screen.findByTestId('audit-events-table')).toBeInTheDocument();

    // Transition to offline state renders offline status pill and retry control cleanly.
    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });

    expect(await screen.findByTestId('audit-status-pill')).toHaveTextContent('Offline');
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    expect(screen.getByTestId('audit-retry')).toBeInTheDocument();
  });

  it('AC4: Given viewer@acme.test without audit:read, actions are hidden and forbidden state renders', async () => {
    const fetchImpl = vi.fn(async () => new Response('{}', { status: 200 }));
    renderAudit({ permissions: VIEWER_PERMS, fetchImpl });

    expect(await screen.findByTestId('shell-forbidden')).toBeInTheDocument();
    expect(screen.queryByTestId('audit-filter')).not.toBeInTheDocument();
    expect(screen.queryByTestId('audit-export')).not.toBeInTheDocument();
    expect(fetchImpl).not.toHaveBeenCalled();
  });

  it('AC5 & AC6: Renders loading and empty lifecycle states cleanly with visible text status labels', async () => {
    const fetchImpl = vi.fn(async () =>
      new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    const { unmount } = renderAudit({ fetchImpl, forcedState: 'loading' });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.getByTestId('audit-status-pill')).toHaveTextContent('Loading');
    unmount();

    renderAudit({ fetchImpl });
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    expect(screen.getByTestId('audit-status-pill')).toHaveTextContent('Empty');
  });

  it('CR-030 AC4: switches to Platform Audit scope, searches, inspects metadata drawer, and exports JSON', async () => {
    const user = userEvent.setup();
    const downloads: AuditExportResult[] = [];
    const seenUrls: string[] = [];

    const fetchImpl = vi.fn(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
      seenUrls.push(url);
      if (url.includes('/api/v1/platform/audit/export')) {
        return new Response(
          JSON.stringify({
            exported_at: '2026-12-13T20:00:00Z',
            count: 1,
            chain_valid: true,
            items: [
              {
                id: '01J00000000000000000PLAT01',
                at: '2026-12-13T19:59:00Z',
                scope: 'platform',
                actor: 'operator@hugo.test',
                action: 'platform.org.created',
                resource_type: 'org',
                resource_id: '01J0000000000000000000ACME',
                outcome: 'allow',
                reason: 'Provisioned Acme Robotics',
                request_id: 'req-trace-99',
                metadata: { org_name: 'Acme Robotics', slug: 'acme' },
                hash_prev: '0000',
                hash: 'abcd1234',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/platform/audit/events')) {
        return new Response(
          JSON.stringify({
            chain_valid: true,
            items: [
              {
                id: '01J00000000000000000PLAT01',
                at: '2026-12-13T19:59:00Z',
                scope: 'platform',
                account_id: '01J0000000000000000000ACME',
                actor: 'operator@hugo.test',
                action: 'platform.org.created',
                resource_type: 'org',
                resource_id: '01J0000000000000000000ACME',
                outcome: 'allow',
                reason: 'Provisioned Acme Robotics',
                request_id: 'req-trace-99',
                metadata: { org_name: 'Acme Robotics', slug: 'acme' },
                hash_prev: '0000',
                hash: 'abcd1234',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ items: SAMPLE_EVENTS }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as unknown as typeof fetch;

    renderAudit({
      permissions: [
        { obj: 'audit', act: 'read' },
        { obj: 'platform_audit', act: 'read' },
        { obj: 'self', act: 'read' },
      ],
      fetchImpl,
      onDownload: (res) => downloads.push(res),
    });

    await waitFor(() => {
      expect(screen.getByTestId('audit-scope-platform')).toBeInTheDocument();
    });

    // Verify search input has generous oval horizontal padding (CR-032).
    const searchInput = screen.getByTestId('audit-filter-search');
    expect(searchInput.style.paddingLeft).toBe('14px');
    expect(searchInput.style.paddingRight).toBe('14px');

    await user.click(screen.getByTestId('audit-scope-platform'));
    await waitFor(() => {
      expect(screen.getByTestId('audit-row-01J00000000000000000PLAT01')).toBeInTheDocument();
    });

    // Human-readable org name displays by default; clicking toggles raw ID and outside click reverts.
    const orgLabel = screen.getByTestId('audit-org-label-01J00000000000000000PLAT01');
    expect(orgLabel).toHaveTextContent('Acme Robotics');
    expect(orgLabel).toHaveAttribute('title', 'ID: 01J0000000000000000000ACME');
    await user.click(orgLabel);
    expect(orgLabel).toHaveTextContent('01J0000000000000000000ACME');
    await user.click(searchInput);
    expect(orgLabel).toHaveTextContent('Acme Robotics');

    // Search + resource_type filter applies cleanly.
    await user.type(searchInput, 'acme');
    await user.type(screen.getByTestId('audit-filter-resource-type'), 'org');
    await user.click(screen.getByTestId('audit-filter'));
    await waitFor(() => {
      expect(
        seenUrls.some((u) => u.includes('/api/v1/platform/audit/events') && u.includes('q=acme') && u.includes('resource_type=org')),
      ).toBe(true);
    });

    // Clicking Inspect opens the event detail drawer with formatted metadata & request ID.
    await user.click(screen.getByTestId('audit-inspect-01J00000000000000000PLAT01'));
    const drawer = await screen.findByTestId('audit-detail-drawer');
    expect(drawer).toHaveTextContent('req-trace-99');
    expect(drawer).toHaveTextContent('Provisioned Acme Robotics');
    expect(screen.getByTestId('audit-detail-metadata')).toHaveTextContent('"org_name": "Acme Robotics"');
    await user.click(screen.getByTestId('audit-detail-close'));

    // JSON export downloads platform audit payload.
    await user.click(screen.getByTestId('audit-export-json'));
    await waitFor(() => {
      expect(downloads).toHaveLength(1);
      expect(downloads[0]?.format).toBe('json');
      expect(downloads[0]?.rowCount).toBe(1);
    });

    // Platform scope hides org-only kind/bot filters and exposes account_id filter.
    expect(screen.queryByTestId('audit-filter-kind')).not.toBeInTheDocument();
    expect(screen.queryByTestId('audit-filter-bot')).not.toBeInTheDocument();
    const accountInput = screen.getByTestId('audit-filter-account');
    await user.type(accountInput, 'acme');
    await user.click(screen.getByTestId('audit-filter'));
    await waitFor(() => {
      expect(
        seenUrls.some(
          (u) => u.includes('/api/v1/platform/audit/events') && u.includes('account_id=acme'),
        ),
      ).toBe(true);
    });
  });

  it('CR-030 AC4: S53 platform audit enforces platform_audit:read without falling back to org audit', async () => {
    const fetchImpl = vi.fn(async () => {
      return new Response(JSON.stringify({ items: SAMPLE_EVENTS }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as unknown as typeof fetch;

    renderAudit({
      permissions: OWNER_PERMS, // has audit:read but NOT platform_audit:read
      fetchImpl,
      initialScope: 'platform',
    });

    expect(screen.getByTestId('screen-platform-audit')).toBeInTheDocument();
    expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
    expect(fetchImpl).not.toHaveBeenCalled();
  });
});
