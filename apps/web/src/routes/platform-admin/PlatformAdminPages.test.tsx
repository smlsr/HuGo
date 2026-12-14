import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createMemoryHistory } from '@tanstack/react-router';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it } from 'vitest';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import {
  AuthProvider,
  createAuthController,
  toPermissionSet,
  type PermissionCheck,
} from '../../app/auth';
import { WebAppShell } from '../../app/router';
import {
  PlatformAdminsPage,
  PlatformBifrostPage,
  PlatformMaintenancePage,
  PlatformModelsKeysPage,
  PlatformOtelPage,
  PlatformSecretsPage,
} from './index';

const ALL_PLATFORM_PERMS: PermissionCheck[] = [
  { obj: 'platform_maintenance', act: 'read' },
  { obj: 'platform_maintenance', act: 'write' },
  { obj: 'platform_admin', act: 'read' },
  { obj: 'platform_admin', act: 'write' },
  { obj: 'platform_admin', act: 'admin' },
  { obj: 'platform_secret', act: 'read' },
  { obj: 'platform_secret', act: 'write' },
  { obj: 'platform_secret', act: 'admin' },
  { obj: 'platform_otel', act: 'read' },
  { obj: 'platform_otel', act: 'write' },
  { obj: 'platform_otel', act: 'admin' },
  { obj: 'platform_bifrost', act: 'read' },
  { obj: 'platform_bifrost', act: 'write' },
  { obj: 'platform_bifrost', act: 'admin' },
];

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
        id: '01JOPERATOR000000000000001',
        accountId: '01JACME0000000000000000001',
        email: 'operator@hugo.test',
        name: 'Platform Operator',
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
  Object.defineProperty(window.navigator, 'onLine', {
    configurable: true,
    value: true,
  });
});

describe('CAP-PLAT-ADMIN-WEB S39-S43 Platform Admin Screens', () => {
  it('AC1: non-platform user sees Platform navigation and actions hidden/disabled strictly from getMyPermissions', async () => {
    const nonPlatformFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/api/v1/me/permissions')) {
        return new Response(
          JSON.stringify({
            permissions: [
              { obj: 'bot', act: 'read' },
              { obj: 'self', act: 'read' },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.includes('/api/v1/me')) {
        return new Response(
          JSON.stringify({
            user_id: '01JUSEROWNER00000000000001',
            account_id: '01JACME0000000000000000001',
            email: 'owner@acme.test',
            name: 'Acme Owner',
            role: 'owner',
            auth_type: 'session',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ status: 'ok', services: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    const history = createMemoryHistory({ initialEntries: ['/'] });
    const view = render(
      <WebAppShell
        history={history}
        queryClient={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
        apiOptions={{ fetch: nonPlatformFetch }}
      />,
    );

    expect(await screen.findByTestId('screen-roster')).toBeInTheDocument();
    expect(screen.queryByTestId('nav-platform-maintenance')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-platform-admins')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-platform-secrets')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-platform-otel')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-platform-bifrost')).not.toBeInTheDocument();
    expect(screen.queryByTestId('nav-platform-plans')).not.toBeInTheDocument();
    view.unmount();

    // Direct render without platform permissions renders denied state with zero mutation buttons
    renderWithAuth({
      permissions: [{ obj: 'bot', act: 'read' }],
      customFetch: nonPlatformFetch,
      children: <PlatformMaintenancePage />,
    });
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.queryByTestId('maintenance-mode-toggle')).not.toBeInTheDocument();
  });

  it('AC2: Platform Admins S40 enforces 409 last-active-admin protection with visible status label and zero optimistic removal', async () => {
    const user = userEvent.setup();
    const admins = [
      {
        id: 'plat-admin-1',
        email: 'operator@hugo.test',
        role_label: 'Platform Admin',
        last_active_at: '2026-12-12T16:00:00Z',
        is_last_active_admin: true,
      },
    ];

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/platform/admins' && method === 'GET') {
        return new Response(JSON.stringify({ items: admins }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/admins/plat-admin-1' && method === 'DELETE') {
        return new Response(
          JSON.stringify({ detail: 'Cannot revoke the last active Platform Admin' }),
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/admins' && method === 'POST') {
        const added = {
          id: 'plat-admin-2',
          email: 'backup-op@hugo.test',
          role_label: 'Platform Admin',
          last_active_at: '2026-12-12T17:00:00Z',
          is_last_active_admin: false,
        };
        admins.push(added);
        return new Response(JSON.stringify(added), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: stubFetch,
      children: <PlatformAdminsPage />,
    });

    expect(await screen.findByTestId('platform-admin-row-plat-admin-1')).toBeInTheDocument();

    // Attempt to revoke last active admin -> 409 surfaced with visible label, row remains intact!
    await user.click(screen.getByTestId('platform-admin-revoke'));
    const banner = await screen.findByTestId('platform-admin-banner');
    expect(banner).toHaveTextContent('Last Active Admin Protected (409)');
    expect(screen.getByTestId('platform-admin-row-plat-admin-1')).toBeInTheDocument();

    // Open audit detail (`platform-admin-audit-open`) and promote (`platform-admin-add` -> `platform-admin-promote`)
    await user.click(screen.getByTestId('platform-admin-audit-open'));
    expect(screen.getByTestId('platform-admin-audit-detail')).toHaveTextContent('operator@hugo.test');

    await user.click(screen.getByTestId('platform-admin-add'));
    await user.type(screen.getByTestId('platform-admin-email-input'), 'backup-op@hugo.test');
    await user.click(screen.getByTestId('platform-admin-promote'));
    expect(await screen.findByTestId('platform-admin-row-plat-admin-2')).toBeInTheDocument();
  });

  it('AC3: Maintenance S39, OTel S42, and Bifrost S43 validate/save/reload/restart and mode toggle produce visible results', async () => {
    const user = userEvent.setup();
    let maint = {
      maintenance_mode: false,
      drain_state: 'idle',
      cache_state: 'warm',
      fleet_version: '0.1.0.42.abc1234',
      fleet_health: 'ok',
      updated_at: '2026-12-12T16:00:00Z',
    };
    let otelStatus = {
      service: 'hugo-otel-collector',
      health: 'ok',
      exporter_mode: 'googlecloud',
      project_id: 'hugo-prod',
      reload_mode: 'sighup',
    };
    let otelConfig = {
      revision: 'rev-1',
      config_text: 'receivers:\n  otlp:\n    protocols:\n      grpc: {}',
      exporter_mode: 'googlecloud',
      project_id: 'hugo-prod',
    };
    let bifrostStatus = {
      service: 'hugo-bifrost',
      health: 'ok',
      active_provider_pools: ['google', 'anthropic'],
      google_backend_mode: 'google_vertex',
      reload_mode: 'reload_or_restart',
    };
    let bifrostConfig = {
      revision: 'bf-1',
      config_text: 'providers:\n  google:\n    mode: google_vertex',
      google_backend_mode: 'google_vertex',
      default_vertex_project_id: 'hugo-prod',
      default_vertex_region: 'us-central1',
    };
    const providers = [
      {
        provider_id: 'google',
        provider: 'google',
        credential_source: 'platform_managed',
        health: 'ok',
        fingerprint: 'adc',
        rotated_at: '2026-12-12T16:00:00Z',
      },
    ];

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/platform/maintenance' && method === 'GET') {
        return new Response(JSON.stringify(maint), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/maintenance' && method === 'PUT') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as Record<string, unknown>;
        maint = {
          ...maint,
          maintenance_mode:
            typeof body.maintenance_mode === 'boolean' ? body.maintenance_mode : maint.maintenance_mode,
          drain_state: body.drain_action === 'start' ? 'draining' : maint.drain_state,
          cache_state: body.cache_action === 'reconcile' ? 'reconciling' : maint.cache_state,
        };
        return new Response(JSON.stringify(maint), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/healthz') {
        return new Response(
          JSON.stringify({ status: 'ok', services: [{ service: 'hugo-cloud', version: '0.1.0.42.abc1234' }] }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/otel/status') {
        return new Response(JSON.stringify(otelStatus), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/otel/config' && method === 'GET') {
        return new Response(JSON.stringify(otelConfig), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/otel/validate') {
        return new Response(JSON.stringify({ ok: true, messages: ['pipeline valid'] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/otel/config' && method === 'PUT') {
        otelConfig = { ...otelConfig, revision: 'rev-2' };
        return new Response(JSON.stringify(otelConfig), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/otel/reload') {
        otelStatus = { ...otelStatus, reload_mode: 'sighup', health: 'ok' };
        return new Response(JSON.stringify(otelStatus), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/otel/restart') {
        otelStatus = { ...otelStatus, reload_mode: 'supervised_restart', health: 'ok' };
        return new Response(JSON.stringify(otelStatus), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/status') {
        return new Response(JSON.stringify(bifrostStatus), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/config' && method === 'GET') {
        return new Response(JSON.stringify(bifrostConfig), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/config' && method === 'PUT') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as Partial<typeof bifrostConfig>;
        bifrostConfig = {
          ...bifrostConfig,
          google_backend_mode: body.google_backend_mode ?? bifrostConfig.google_backend_mode,
          revision: 'bf-2',
        };
        bifrostStatus = { ...bifrostStatus, google_backend_mode: bifrostConfig.google_backend_mode };
        return new Response(JSON.stringify(bifrostConfig), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/validate') {
        return new Response(JSON.stringify({ ok: true, messages: ['routing valid'] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/reload') {
        return new Response(JSON.stringify({ ...bifrostStatus, reload_mode: 'reload' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/restart') {
        return new Response(JSON.stringify({ ...bifrostStatus, reload_mode: 'supervised_restart' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/providers') {
        return new Response(JSON.stringify({ items: providers }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname.endsWith('/test')) {
        return new Response(JSON.stringify({ ok: true, messages: ['provider connection healthy'] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    // S39 Maintenance
    const maintView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: stubFetch,
      children: <PlatformMaintenancePage />,
    });
    expect(await screen.findByTestId('maintenance-mode-status')).toHaveTextContent('Normal Operations');
    await user.click(screen.getByTestId('maintenance-mode-toggle'));
    expect(await screen.findByTestId('maintenance-mode-status')).toHaveTextContent('Maintenance Active');
    await user.click(screen.getByTestId('maintenance-drain-run'));
    expect(await screen.findByTestId('maintenance-drain-status')).toHaveTextContent('draining');
    await user.click(screen.getByTestId('maintenance-cache-reconcile'));
    expect(await screen.findByTestId('maintenance-cache-status')).toHaveTextContent('reconciling');
    await user.click(screen.getByTestId('maintenance-fleet-refresh'));
    expect(await screen.findByTestId('maintenance-fleet-summary')).toHaveTextContent('0.1.0.42.abc1234');
    maintView.unmount();

    // S42 OTel
    const otelView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: stubFetch,
      children: <PlatformOtelPage />,
    });
    expect(await screen.findByTestId('otel-status-card')).toHaveTextContent('hugo-otel-collector');
    await user.click(screen.getByTestId('otel-config-validate'));
    expect(await screen.findByTestId('otel-validation-result')).toHaveTextContent('Validation passed');
    await user.click(screen.getByTestId('otel-config-save'));
    expect(await screen.findByTestId('otel-action-banner')).toHaveTextContent('rev-2');
    await user.click(screen.getByTestId('otel-reload'));
    expect(await screen.findByTestId('otel-action-banner')).toHaveTextContent('OTel Collector reloaded');
    await user.click(screen.getByTestId('otel-restart'));
    expect(await screen.findByTestId('otel-action-banner')).toHaveTextContent('supervised restart');
    otelView.unmount();

    // S58 Models & Keys (Gemini backend mode + upstream provider probe)
    const modelsKeysView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: stubFetch,
      children: <PlatformModelsKeysPage />,
    });
    expect(await screen.findByTestId('models-google-mode-pill')).toHaveTextContent('Google Vertex AI');
    const googleModePick = await screen.findByTestId('models-google-mode-pick');
    await user.selectOptions(googleModePick, 'google_ai_studio');
    expect(await screen.findByTestId('models-google-mode-pill')).toHaveTextContent('Google AI Studio');
    await user.type(screen.getByTestId('models-provider-filter'), 'google');
    await user.click(screen.getByTestId('models-provider-test'));
    expect(await screen.findByTestId('models-probe-google')).toHaveTextContent('Probe healthy');
    modelsKeysView.unmount();

    // S43 Bifrost Manager (router config validate/save, reload, restart)
    renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: stubFetch,
      children: <PlatformBifrostPage />,
    });
    expect(await screen.findByTestId('bifrost-google-mode-pill')).toHaveTextContent('Google AI Studio');
    await user.click(screen.getByTestId('bifrost-config-validate'));
    expect(await screen.findByTestId('bifrost-validation-result')).toHaveTextContent('Config valid');
    await user.click(screen.getByTestId('bifrost-config-save'));
    expect(await screen.findByTestId('bifrost-action-banner')).toHaveTextContent('bf-2');
    await user.click(screen.getByTestId('bifrost-reload'));
    expect(await screen.findByTestId('bifrost-action-banner')).toHaveTextContent('Bifrost reloaded');
    await user.click(screen.getByTestId('bifrost-restart'));
    expect(await screen.findByTestId('bifrost-action-banner')).toHaveTextContent('supervised restart');
  });

  it('AC4: Platform Secrets S41 and Bifrost provider key rotation display masked fingerprints only with zero plaintext in DOM', async () => {
    const user = userEvent.setup();
    const PLATFORM_SECRET = 'AIzaSyPlatformSecretKeyNeverRender123';
    const ROTATED_PROVIDER_KEY = 'AIzaSyRotatedProviderKeyNeverRender456';

    const secrets = [
      {
        id: 'ps_gemini_platform',
        name: 'GEMINI_API_KEY',
        plane: 'platform_managed',
        provider: 'google_ai_studio',
        fingerprint: 'sha256:3f3a',
        version: '5',
        rotated_at: '2026-12-12T10:00:00Z',
        health: 'ok',
      },
    ];

    const stubFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/platform/secrets' && method === 'GET') {
        return new Response(JSON.stringify({ items: secrets }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/secrets' && method === 'POST') {
        const created = {
          id: 'ps_otel_token',
          name: 'OTEL_INGEST_KEY',
          plane: 'platform_managed',
          provider: 'otel',
          fingerprint: 'sha256:9b12',
          version: '1',
          rotated_at: '2026-12-12T18:00:00Z',
          health: 'ok',
        };
        secrets.push(created);
        return new Response(JSON.stringify(created), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/secrets/ps_gemini_platform/rotate') {
        secrets[0] = { ...secrets[0]!, version: '6', fingerprint: 'sha256:7a90' };
        return new Response(JSON.stringify(secrets[0]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/secrets/ps_gemini_platform/revoke') {
        secrets[0] = { ...secrets[0]!, version: 'revoked', health: 'revoked' };
        return new Response(JSON.stringify(secrets[0]), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/status') {
        return new Response(
          JSON.stringify({ service: 'hugo-bifrost', health: 'ok', google_backend_mode: 'google_ai_studio' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/config') {
        return new Response(
          JSON.stringify({ revision: 'bf-1', config_text: 'providers: {}', google_backend_mode: 'google_ai_studio' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/providers') {
        return new Response(
          JSON.stringify({
            items: [
              {
                provider_id: 'google',
                provider: 'google',
                credential_source: 'platform_managed',
                health: 'ok',
                fingerprint: 'sha256:old1',
                rotated_at: '2026-12-12T16:00:00Z',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/providers/google/secret' && method === 'PUT') {
        return new Response(
          JSON.stringify({
            provider_id: 'google',
            provider: 'google',
            credential_source: 'platform_managed',
            health: 'ok',
            fingerprint: 'sha256:af92',
            rotated_at: '2026-12-12T19:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    const secretsView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: stubFetch,
      children: <PlatformSecretsPage />,
    });

    expect(await screen.findByTestId('platform-secret-row-ps_gemini_platform')).toHaveTextContent(
      'sha256:3f3a',
    );
    expect(screen.getByTestId('platform-secret-row-ps_gemini_platform')).toHaveTextContent(
      'platform_managed',
    );

    // Create platform secret (masked write-only, zero plaintext in DOM)
    await user.click(screen.getByTestId('platform-secret-create'));
    await user.type(screen.getByTestId('platform-secret-name-input'), 'OTEL_INGEST_KEY');
    const secInput = screen.getByTestId('platform-secret-value-input');
    expect(secInput).toHaveAttribute('type', 'password');
    await user.type(secInput, PLATFORM_SECRET);
    await user.click(screen.getByTestId('platform-secret-submit'));
    expect(await screen.findByText('OTEL_INGEST_KEY')).toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain(PLATFORM_SECRET);

    // Filter, rotate, revoke
    await user.type(screen.getByTestId('platform-secret-filter'), 'GEMINI');
    await waitFor(() => {
      expect(screen.queryByText('OTEL_INGEST_KEY')).not.toBeInTheDocument();
    });
    await user.click(screen.getByTestId('platform-secret-rotate'));
    await user.type(screen.getByTestId('platform-secret-rotate-input'), ROTATED_PROVIDER_KEY);
    await user.click(screen.getByTestId('platform-secret-rotate-submit'));
    expect(await screen.findByTestId('platform-secret-banner')).toHaveTextContent('sha256:7a90');
    expect(document.body.innerHTML).not.toContain(ROTATED_PROVIDER_KEY);

    await user.click(screen.getByTestId('platform-secret-revoke'));
    expect(await screen.findByText('Revoked')).toBeInTheDocument();
    secretsView.unmount();

    // S58 Models & Keys provider key rotate (masked write-only, zero plaintext in DOM)
    renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: stubFetch,
      children: <PlatformModelsKeysPage />,
    });
    await user.click(await screen.findByTestId('models-provider-secret-rotate'));
    const provInput = screen.getByTestId('models-provider-secret-input');
    expect(provInput).toHaveAttribute('type', 'password');
    await user.type(provInput, ROTATED_PROVIDER_KEY);
    await user.click(screen.getByTestId('models-provider-secret-submit'));
    expect(await screen.findByTestId('models-action-banner')).toHaveTextContent('sha256:af92');
    expect(document.body.innerHTML).not.toContain(ROTATED_PROVIDER_KEY);
  });

  it('AC5: renders all 5 screen states (loading, empty, error, ready, offline) on Platform Admin screens', async () => {
    // 1. Loading & Empty on PlatformSecretsPage
    let resolvePending: (res: Response) => void = () => {};
    const pendingView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: () =>
        new Promise<Response>((resolve) => {
          resolvePending = resolve;
        }),
      children: <PlatformSecretsPage />,
    });
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    resolvePending(
      new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    await waitFor(() => {
      expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    });
    pendingView.unmount();

    // 2. Error on PlatformOtelPage
    const errView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: async () => new Response(JSON.stringify({ detail: 'Collector unreachable' }), { status: 500 }),
      children: <PlatformOtelPage />,
    });
    await waitFor(() => {
      expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    });
    errView.unmount();

    // 3. Offline across all 5 Platform Admin screens (S39-S43)
    Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false });
    const dummyFetch: typeof fetch = async () => new Response('{}', { status: 200 });

    const screens = [
      <PlatformMaintenancePage key="s39" />,
      <PlatformAdminsPage key="s40" />,
      <PlatformSecretsPage key="s41" />,
      <PlatformOtelPage key="s42" />,
      <PlatformBifrostPage key="s43" />,
    ];

    for (const node of screens) {
      const view = renderWithAuth({
        permissions: ALL_PLATFORM_PERMS,
        customFetch: dummyFetch,
        children: node,
      });
      expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
      view.unmount();
    }
  });

  it('Bugbot R1 #1-#5: enforces guard order when offline/loading, healthz fleet version & errors, secret clearing, Bifrost ADC/mode safety, and reachable empty states', async () => {
    const user = userEvent.setup();

    // #1: Unauthorized + offline must render shell-forbidden with zero interactive controls,
    // and permissionsLoaded=false must render loading with zero API calls.
    Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false });
    let fetchCalls = 0;
    const countingFetch: typeof fetch = async () => {
      fetchCalls += 1;
      return new Response('{}', { status: 200 });
    };

    const platformPages = [
      <PlatformMaintenancePage key="s39" />,
      <PlatformAdminsPage key="s40" />,
      <PlatformSecretsPage key="s41" />,
      <PlatformOtelPage key="s42" />,
      <PlatformBifrostPage key="s43" />,
    ];
    for (const page of platformPages) {
      const v = renderWithAuth({
        permissions: [{ obj: 'bot', act: 'read' }],
        customFetch: countingFetch,
        children: page,
      });
      expect(screen.getByTestId('shell-forbidden')).toBeInTheDocument();
      expect(document.querySelector('[data-state="offline"]')).not.toBeInTheDocument();
      expect(screen.queryByTestId('maintenance-fleet-refresh')).not.toBeInTheDocument();
      expect(screen.queryByTestId('platform-secret-filter')).not.toBeInTheDocument();
      expect(screen.queryByTestId('bifrost-provider-filter')).not.toBeInTheDocument();
      v.unmount();
    }
    expect(fetchCalls).toBe(0);

    // permissionsLoaded=false -> loading state, zero fetches
    Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: true });
    const loadingBundle = createHugoApiClient({ fetch: countingFetch, baseUrl: '' });
    const loadingController = createAuthController({
      apiClient: loadingBundle.client,
      tokenStore: loadingBundle.tokenStore,
      initialState: {
        status: 'authenticated',
        user: { id: '01JOP', email: 'operator@hugo.test' },
        permissions: toPermissionSet([]),
        permissionsLoaded: false,
      },
    });
    const permLoadingView = render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <ApiClientProvider bundle={loadingBundle}>
          <AuthProvider controller={loadingController}>
            <PlatformMaintenancePage />
          </AuthProvider>
        </ApiClientProvider>
      </QueryClientProvider>,
    );
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.queryByTestId('shell-forbidden')).not.toBeInTheDocument();
    expect(fetchCalls).toBe(0);
    permLoadingView.unmount();

    // #2: Maintenance refresh calls /api/v1/healthz?all=true, reads top-level FleetReport.version,
    // and surfaces error banner when /api/v1/healthz fails.
    let failHealth = false;
    let sawAllParam = false;
    const maintFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const parsed = new URL(url, 'http://localhost');
      if (parsed.pathname === '/api/v1/platform/maintenance') {
        return new Response(
          JSON.stringify({
            maintenance_mode: false,
            drain_state: 'idle',
            cache_state: 'warm',
            fleet_health: 'ok',
            updated_at: '2026-12-12T16:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/healthz') {
        sawAllParam = parsed.searchParams.get('all') === 'true';
        if (failHealth) {
          return new Response(JSON.stringify({ detail: 'Fleet probe failed' }), {
            status: 503,
            headers: { 'Content-Type': 'application/problem+json' },
          });
        }
        return new Response(
          JSON.stringify({ status: 'ok', version: '1.9.0-top-level', services: [] }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };

    const maintView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: maintFetch,
      children: <PlatformMaintenancePage />,
    });
    expect(await screen.findByTestId('maintenance-mode-status')).toBeInTheDocument();
    await user.click(screen.getByTestId('maintenance-fleet-refresh'));
    expect(await screen.findByTestId('maintenance-fleet-summary')).toHaveTextContent('1.9.0-top-level');
    expect(sawAllParam).toBe(true);

    failHealth = true;
    await user.click(screen.getByTestId('maintenance-fleet-refresh'));
    expect(await screen.findByTestId('maintenance-action-banner')).toHaveTextContent('Fleet probe failed');
    maintView.unmount();

    // #3: PlatformSecretsPage clears draft secret inputs when form closes or row is filtered out.
    const secretsClearFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/api/v1/platform/secrets')) {
        return new Response(
          JSON.stringify({
            items: [
              {
                id: 'ps_1',
                name: 'ALPHA_KEY',
                plane: 'platform_managed',
                provider: 'openai',
                fingerprint: 'sha256:aaa1',
                version: '1',
                health: 'ok',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };
    const secClearView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: secretsClearFetch,
      children: <PlatformSecretsPage />,
    });
    await screen.findByTestId('platform-secret-row-ps_1');
    await user.click(screen.getByTestId('platform-secret-create'));
    await user.type(screen.getByTestId('platform-secret-value-input'), 'UnsentSecret123');
    await user.click(screen.getByTestId('platform-secret-create')); // close
    await user.click(screen.getByTestId('platform-secret-create')); // reopen
    expect(screen.getByTestId('platform-secret-value-input')).toHaveValue('');

    await user.click(screen.getByTestId('platform-secret-rotate'));
    await user.type(screen.getByTestId('platform-secret-rotate-input'), 'UnsentRotate456');
    await user.type(screen.getByTestId('platform-secret-filter'), 'NONEXISTENT');
    await user.clear(screen.getByTestId('platform-secret-filter'));
    expect(screen.queryByTestId('platform-secret-rotate-form')).not.toBeInTheDocument();
    secClearView.unmount();

    // #4: Bifrost mode switch sends persisted config_text (preserving unsaved textarea edits),
    // reverts on error, and hides Google API-key rotation in Vertex ADC mode.
    const capturedConfigPuts: Array<Record<string, unknown>> = [];
    let failModePut = false;
    const bifrostFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');
      if (parsed.pathname === '/api/v1/platform/bifrost/status') {
        return new Response(
          JSON.stringify({ service: 'hugo-bifrost', health: 'ok', google_backend_mode: 'google_vertex' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/config' && method === 'GET') {
        return new Response(
          JSON.stringify({
            revision: 'bf-10',
            config_text: 'persisted: true',
            google_backend_mode: 'google_vertex',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/config' && method === 'PUT') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        capturedConfigPuts.push(JSON.parse(raw) as Record<string, unknown>);
        if (failModePut) {
          return new Response(JSON.stringify({ detail: 'Mode switch rejected' }), {
            status: 422,
            headers: { 'Content-Type': 'application/problem+json' },
          });
        }
        return new Response(
          JSON.stringify({
            revision: 'bf-11',
            config_text: 'persisted: true',
            google_backend_mode: 'google_ai_studio',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/providers') {
        return new Response(
          JSON.stringify({
            items: [
              {
                provider_id: 'google',
                provider: 'google',
                credential_source: 'platform_managed',
                health: 'ok',
                fingerprint: 'adc',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };
    const mkView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: bifrostFetch,
      children: <PlatformModelsKeysPage />,
    });
    expect(await screen.findByTestId('models-provider-adc-google')).toHaveTextContent(
      'Uses Vertex AI ADC',
    );
    expect(screen.queryByTestId('models-provider-secret-rotate')).not.toBeInTheDocument();

    // Switching Gemini backend mode preserves persisted config_text and reverts cleanly on error
    failModePut = true;
    await user.selectOptions(screen.getByTestId('models-google-mode-pick'), 'google_ai_studio');
    expect(await screen.findByTestId('models-action-banner')).toHaveTextContent('Mode switch rejected');
    expect(capturedConfigPuts[0]?.config_text).toBe('persisted: true');
    expect(screen.getByTestId('models-google-mode-pick')).toHaveValue('google_vertex');
    mkView.unmount();

    // #5: Reachable empty states on Maintenance, OTel, and Bifrost
    const emptyFetch: typeof fetch = async (input) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      if (url.includes('/providers')) {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.includes('/maintenance')) {
        return new Response(JSON.stringify({ version: 0, audit_id: null }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };
    for (const emptyPage of [
      <PlatformMaintenancePage key="e-maint" />,
      <PlatformOtelPage key="e-otel" />,
      <PlatformBifrostPage key="e-bifrost" />,
    ]) {
      const ev = renderWithAuth({
        permissions: ALL_PLATFORM_PERMS,
        customFetch: emptyFetch,
        children: emptyPage,
      });
      await waitFor(() => {
        expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
      });
      ev.unmount();
    }
  });

  it('Bugbot R2b #1-#3: invalidates Bifrost providers on config save with requested-mode fallback and preserves live OTel/Bifrost telemetry when config revision is absent', async () => {
    const user = userEvent.setup();

    // #1: Switching google_backend_mode invalidates BIFROST_PROVIDERS_KEY and falls back to requested mode when PUT response omits google_backend_mode
    let providersFetches = 0;
    let currentMode: 'google_vertex' | 'google_ai_studio' = 'google_vertex';
    const modeSwitchFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/platform/bifrost/status') {
        return new Response(
          JSON.stringify({ service: 'hugo-bifrost', health: 'ok', google_backend_mode: currentMode }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/config' && method === 'GET') {
        return new Response(
          JSON.stringify({ revision: 'bf-20', config_text: 'providers: {}', google_backend_mode: currentMode }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/config' && method === 'PUT') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as { google_backend_mode?: 'google_vertex' | 'google_ai_studio' };
        currentMode = body.google_backend_mode ?? currentMode;
        // Intentionally omit google_backend_mode in PUT response to verify fallback to requested mode
        return new Response(
          JSON.stringify({ revision: 'bf-21', config_text: 'providers: {}' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/bifrost/providers') {
        providersFetches += 1;
        return new Response(
          JSON.stringify({
            items: [
              {
                provider_id: 'google',
                provider: currentMode === 'google_ai_studio' ? 'gemini_ai_studio' : 'google_vertex',
                credential_source: 'platform_managed',
                health: 'ok',
                fingerprint: currentMode === 'google_ai_studio' ? 'sha256:key1' : 'adc',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('{}', { status: 404 });
    };

    const mkModeView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: modeSwitchFetch,
      children: <PlatformModelsKeysPage />,
    });
    expect(await screen.findByText('google_vertex')).toBeInTheDocument();
    expect(providersFetches).toBe(1);

    await user.selectOptions(screen.getByTestId('models-google-mode-pick'), 'google_ai_studio');
    expect(await screen.findByTestId('models-action-banner')).toHaveTextContent(
      'Google AI Studio (API key)',
    );
    await waitFor(() => {
      expect(providersFetches).toBeGreaterThanOrEqual(2);
      expect(screen.getByText('gemini_ai_studio')).toBeInTheDocument();
    });
    mkModeView.unmount();

    // #2: OTel live status telemetry NEVER triggers empty state when no config revision exists yet
    const otelLiveNoRevView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: async (input) => {
        const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
        if (url.includes('/otel/status')) {
          return new Response(
            JSON.stringify({
              service: 'hugo-otel-collector',
              health: 'ok',
              exporter_mode: 'googlecloud',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(JSON.stringify({ audit_id: null, version: 0 }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      },
      children: <PlatformOtelPage />,
    });
    expect(await screen.findByTestId('otel-status-card')).toHaveTextContent('hugo-otel-collector');
    expect(document.querySelector('[data-state="empty"]')).not.toBeInTheDocument();
    otelLiveNoRevView.unmount();

    // #3: Bifrost live status telemetry (or non-empty providers) NEVER triggers empty state when no config revision exists yet
    const bfLiveNoRevView = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: async (input) => {
        const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
        if (url.includes('/bifrost/status')) {
          return new Response(
            JSON.stringify({
              service: 'hugo-bifrost',
              health: 'ok',
              google_backend_mode: 'google_vertex',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.includes('/bifrost/providers')) {
          return new Response(JSON.stringify({ items: [] }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(JSON.stringify({ audit_id: null, version: 0 }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      },
      children: <PlatformBifrostPage />,
    });
    expect(await screen.findByTestId('bifrost-status-card')).toHaveTextContent('hugo-bifrost');
    expect(document.querySelector('[data-state="empty"]')).not.toBeInTheDocument();
    bfLiveNoRevView.unmount();
  });

  it('CR-031 AC2: PlatformBifrostPage renders HuGo Inference Service overview, strict Cloud Bifrost boundary banner, and click-to-toggle model IDs', async () => {
    const user = userEvent.setup();
    renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: async (input) => {
        const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
        if (url.includes('/bifrost/status')) {
          return new Response(
            JSON.stringify({
              service: 'hugo-bifrost',
              health: 'ok',
              google_backend_mode: 'google_vertex',
              active_provider_pools: ['google'],
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.includes('/bifrost/config')) {
          return new Response(
            JSON.stringify({
              revision: 'rev-1',
              google_backend_mode: 'google_vertex',
              config_text: '{}',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.includes('/bifrost/providers')) {
          return new Response(
            JSON.stringify({
              items: [
                {
                  provider_id: 'google',
                  provider: 'google',
                  credential_source: 'platform_managed',
                  health: 'ok',
                  fingerprint: 'adc',
                },
              ],
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.includes('/bifrost/models')) {
          return new Response(
            JSON.stringify({
              revision: 'rev-1',
              enabled_models: ['hugo/fast'],
              items: [
                {
                  model_id: 'hugo/fast',
                  display_name: 'HuGo Fast',
                  provider: 'hugo',
                  provider_display_name: 'HuGo Inference',
                  upstream_model: 'gemini-2.5-flash',
                  enabled_in_router: true,
                  catalog_enabled: true,
                },
                {
                  model_id: 'hugo/pro',
                  display_name: 'HuGo Pro',
                  provider: 'hugo',
                  provider_display_name: 'HuGo Inference',
                  upstream_model: 'gemini-2.5-pro',
                  enabled_in_router: false,
                  catalog_enabled: true,
                },
              ],
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (url.includes('/bifrost/overview')) {
          return new Response(
            JSON.stringify({
              service_name: 'HuGo Inference Service (Cloud Bifrost Router)',
              routing_plane: 'cloud_bifrost',
              boundary_policy:
                'Cloud Bifrost exclusively executes platform-managed HuGo Inference requests. Team BYOK and Personal BYOK never route through Cloud Bifrost.',
              router_health: 'ok',
              google_backend_mode: 'google_vertex',
              active_provider_pools: ['google'],
              upstream_providers: [],
              offered_models: [
                {
                  id: 'hugo/fast',
                  display_name: 'HuGo Fast',
                  provider: 'hugo',
                },
              ],
              metering: {
                period_days: 30,
                total_requests: 120,
                total_input_tokens: 50000,
                total_output_tokens: 25000,
                total_cost_micros: 1500000,
                active_org_accounts: 2,
              },
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response('{}', { status: 404 });
      },
      children: <PlatformBifrostPage />,
    });

    expect(await screen.findByTestId('bifrost-boundary-banner')).toHaveTextContent(
      'Team BYOK and Personal BYOK',
    );
    expect(await screen.findByTestId('bifrost-overview-card')).toHaveTextContent('120 requests');
    const modelLabel = screen.getByTestId('bifrost-model-label-hugo/fast');
    expect(modelLabel).toHaveTextContent('HuGo Fast');
    await user.click(modelLabel);
    expect(modelLabel).toHaveTextContent('ID: hugo/fast');
    await user.click(modelLabel);
    expect(modelLabel).toHaveTextContent('HuGo Fast');
  });

  it('CR-023: renders grouped Known Platform Secrets Catalog with accessible (i) popovers, external status pills, filtering, and one-click Set pre-fill', async () => {
    const user = userEvent.setup();
    const GOOGLE_SECRET_PLAINTEXT = 'GOCSPX-NeverShowInDom-CR023-Secret';
    const capturedPosts: Array<Record<string, unknown>> = [];

    const secrets = [
      {
        id: 'ps_gemini_platform',
        name: 'GEMINI_API_KEY',
        plane: 'platform_managed',
        provider: 'google_ai_studio',
        service: 'bifrost',
        fingerprint: 'sha256:gem1',
        version: '3',
        rotated_at: '2026-12-12T10:00:00Z',
        health: 'ok',
      },
      {
        id: 'ps_custom_hook',
        name: 'CUSTOM_WEBHOOK_KEY',
        plane: 'platform_managed',
        provider: 'webhook',
        service: 'hugo-cloud',
        fingerprint: 'sha256:cst9',
        version: '1',
        rotated_at: '2026-12-12T11:00:00Z',
        health: 'ok',
      },
    ];

    const externalStatuses = [
      {
        key: 'HUGO_GOOGLE_OIDC_CLIENT_SECRET',
        configured: true,
        source: 'gsm',
        secret_ref: 'gsm:hugo-google-oidc-client-secret',
      },
      {
        key: 'REDIS_URL',
        configured: true,
        source: 'env',
        secret_ref: 'env:REDIS_URL',
      },
      {
        key: 'KERNEL_API_KEY',
        configured: false,
        source: 'none',
      },
    ];

    const catalogFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/platform/secrets' && method === 'GET') {
        return new Response(
          JSON.stringify({ items: secrets, external_statuses: externalStatuses }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/secrets' && method === 'POST') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as Record<string, unknown>;
        capturedPosts.push(body);
        const created = {
          id: 'ps_google_oidc_secret',
          name: String(body.name ?? ''),
          plane: 'platform_managed',
          provider: String(body.provider ?? ''),
          service: String(body.service ?? 'hugo-cloud'),
          fingerprint: 'sha256:ggl42',
          version: '1',
          rotated_at: '2026-12-13T10:00:00Z',
          health: 'ok',
        };
        secrets.push(created);
        return new Response(JSON.stringify(created), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    const view = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch: catalogFetch,
      children: <PlatformSecretsPage />,
    });

    // 1. All 6 catalog categories and key canonical secrets render cleanly.
    expect(await screen.findByTestId('platform-secrets-catalog')).toBeInTheDocument();
    for (const heading of [
      'Authentication & OIDC',
      'AI & Bifrost Routing',
      'Cloud Stealth Browsers',
      'Companions & Sandboxes',
      'Push, Billing & Mail',
      'Core Infrastructure',
    ]) {
      expect(screen.getByText(heading)).toBeInTheDocument();
    }
    for (const key of [
      'HUGO_GOOGLE_OIDC_CLIENT_ID',
      'HUGO_GOOGLE_OIDC_CLIENT_SECRET',
      'HUGO_BOOTSTRAP_ADMIN_PASSWORD',
      'GEMINI_API_KEY',
      'XAI_API_KEY',
      'BIFROST_ADMIN_KEY',
      'BROWSERBASE_API_KEY',
      'BROWSERBASE_PROJECT_ID',
      'KERNEL_API_KEY',
      'FLY_API_TOKEN',
      'E2B_API_KEY',
      'APNS_KEY',
      'FCM_CREDENTIALS',
      'WEBPUSH_VAPID_PRIVATE',
      'BILLING_WEBHOOK_SECRET',
      'MAIL_INBOUND_SECRET',
      'HUGO_DIRECTORY_SIGNING_KEY',
      'SESSION_SIGNING_KEY',
      'DATABASE_URL',
      'REDIS_URL',
    ]) {
      expect(screen.getByTestId(`secret-info-trigger-${key}`)).toBeInTheDocument();
    }

    // 2. Metadata-only status pills reflect KMS vault, External / GSM, External / Env, and Not set.
    expect(screen.getByTestId('platform-secret-status-GEMINI_API_KEY')).toHaveTextContent('Configured');
    expect(screen.getByTestId('platform-secret-status-HUGO_GOOGLE_OIDC_CLIENT_SECRET')).toHaveTextContent('External / GSM');
    expect(screen.getByTestId('platform-secret-status-REDIS_URL')).toHaveTextContent('External / Env');
    expect(screen.getByTestId('platform-secret-status-KERNEL_API_KEY')).toHaveTextContent('Not set');
    expect(screen.getByTestId('platform-custom-secrets')).toHaveTextContent('CUSTOM_WEBHOOK_KEY');

    // 3. Clicking (i) opens accessible explanation popover; Escape closes it and restores focus.
    const googleTrigger = screen.getByTestId('secret-info-trigger-HUGO_GOOGLE_OIDC_CLIENT_SECRET');
    expect(googleTrigger).toHaveAttribute('aria-label', 'About HUGO_GOOGLE_OIDC_CLIENT_SECRET');
    expect(googleTrigger).toHaveAttribute('aria-expanded', 'false');

    await user.click(googleTrigger);
    expect(googleTrigger).toHaveAttribute('aria-expanded', 'true');
    const googlePopover = screen.getByTestId('secret-info-popover-HUGO_GOOGLE_OIDC_CLIENT_SECRET');
    expect(googlePopover).toHaveTextContent('/api/v1/auth/sso/callback');
    expect(googlePopover).toHaveTextContent('hugo-cloud-api');
    expect(googlePopover).toHaveTextContent('hugo-google-oidc-client-secret');

    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('secret-info-popover-HUGO_GOOGLE_OIDC_CLIENT_SECRET')).not.toBeInTheDocument();
    expect(googleTrigger).toHaveAttribute('aria-expanded', 'false');
    expect(googleTrigger).toHaveFocus();

    // Verify Gemini (i) popover mentions GOOGLE_GEMINI_BACKEND_MODE and Vertex AI ADC default.
    const geminiTrigger = screen.getByTestId('secret-info-trigger-GEMINI_API_KEY');
    await user.click(geminiTrigger);
    expect(screen.getByTestId('secret-info-popover-GEMINI_API_KEY')).toHaveTextContent('google_vertex');
    await user.click(geminiTrigger);
    expect(screen.queryByTestId('secret-info-popover-GEMINI_API_KEY')).not.toBeInTheDocument();

    // 4. One-click Set pre-fills canonical name + provider, shows form (i) trigger, submits write-only value, and wipes input.
    await user.click(screen.getByTestId('platform-secret-set-HUGO_GOOGLE_OIDC_CLIENT_SECRET'));
    expect(screen.getByTestId('platform-secret-create-form')).toBeInTheDocument();
    expect(screen.getByTestId('platform-secret-name-input')).toHaveValue('HUGO_GOOGLE_OIDC_CLIENT_SECRET');
    expect(screen.getByTestId('platform-secret-provider-input')).toHaveValue('google_oidc');
    expect(screen.getByTestId('platform-secret-value-input')).toHaveValue('');

    await user.click(screen.getByTestId('secret-form-info-trigger-HUGO_GOOGLE_OIDC_CLIENT_SECRET'));
    expect(screen.getByTestId('secret-form-info-popover-HUGO_GOOGLE_OIDC_CLIENT_SECRET')).toHaveTextContent(
      'Google OAuth 2.0',
    );
    await user.keyboard('{Escape}');

    await user.type(screen.getByTestId('platform-secret-value-input'), GOOGLE_SECRET_PLAINTEXT);
    await user.click(screen.getByTestId('platform-secret-submit'));

    expect(await screen.findByTestId('platform-secret-banner')).toHaveTextContent('sha256:ggl42');
    expect(capturedPosts).toHaveLength(1);
    expect(capturedPosts[0]?.name).toBe('HUGO_GOOGLE_OIDC_CLIENT_SECRET');
    expect(capturedPosts[0]?.provider).toBe('google_oidc');
    expect(capturedPosts[0]?.service).toBe('hugo-cloud');
    expect(document.body.innerHTML).not.toContain(GOOGLE_SECRET_PLAINTEXT);

    await waitFor(() => {
      expect(screen.getByTestId('platform-secret-status-HUGO_GOOGLE_OIDC_CLIENT_SECRET')).toHaveTextContent('Configured');
    });

    // 5. Filtering narrows both known catalog and custom secrets cleanly.
    const filterInput = screen.getByTestId('platform-secret-filter');
    await user.type(filterInput, 'BROWSERBASE');
    expect(screen.getByTestId('secret-info-trigger-BROWSERBASE_API_KEY')).toBeInTheDocument();
    expect(screen.getByTestId('secret-info-trigger-BROWSERBASE_PROJECT_ID')).toBeInTheDocument();
    expect(screen.queryByTestId('secret-info-trigger-KERNEL_API_KEY')).not.toBeInTheDocument();
    expect(screen.queryByText('CUSTOM_WEBHOOK_KEY')).not.toBeInTheDocument();

    await user.clear(filterInput);
    await user.type(filterInput, 'CUSTOM_WEBHOOK');
    expect(screen.getByText('CUSTOM_WEBHOOK_KEY')).toBeInTheDocument();
    expect(screen.queryByTestId('platform-secrets-catalog')).not.toBeInTheDocument();

    view.unmount();
  });

  it('CR-023: handles pending_ref rows accurately, submits canonical Bifrost vault names, and clears stale service on custom secrets', async () => {
    const user = userEvent.setup();
    const capturedPosts: Array<Record<string, unknown>> = [];

    const secrets: Array<{
      id: string;
      name: string;
      plane: string;
      provider: string;
      service: string;
      fingerprint: string;
      version: string;
      rotated_at: string | null;
      health: string;
    }> = [
      {
        id: 'plat-sec-bifrost-gemini-aistudio',
        name: 'bifrost/google_ai_studio/api_key',
        plane: 'platform_managed',
        provider: 'google_ai_studio',
        service: 'bifrost',
        fingerprint: 'sha256:ref-bifrost-google-ai-studio-v1',
        version: '1',
        rotated_at: null,
        health: 'pending_ref',
      },
      {
        id: 'plat-sec-bifrost-xai',
        name: 'bifrost/xai/api_key',
        plane: 'platform_managed',
        provider: 'xai',
        service: 'bifrost',
        fingerprint: 'sha256:ref-bifrost-xai-v1',
        version: '1',
        rotated_at: null,
        health: 'pending_ref',
      },
    ];

    const externalStatuses = [
      {
        key: 'GEMINI_API_KEY',
        configured: true,
        source: 'gsm',
        secret_ref: 'gsm:hugo-gemini-api-key',
      },
      {
        key: 'XAI_API_KEY',
        configured: false,
        source: 'none',
      },
    ];

    const customFetch: typeof fetch = async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof Request ? input.url : String(input);
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
      const parsed = new URL(url, 'http://localhost');

      if (parsed.pathname === '/api/v1/platform/secrets' && method === 'GET') {
        return new Response(
          JSON.stringify({ items: secrets, external_statuses: externalStatuses }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (parsed.pathname === '/api/v1/platform/secrets' && method === 'POST') {
        const raw = input instanceof Request ? await input.text() : String(init?.body ?? '{}');
        const body = JSON.parse(raw) as Record<string, unknown>;
        capturedPosts.push(body);
        const created = {
          id: `ps_${capturedPosts.length}`,
          name: String(body.name ?? ''),
          plane: 'platform_managed',
          provider: String(body.provider ?? ''),
          service: String(body.service ?? 'bifrost'),
          fingerprint: `sha256:saved${capturedPosts.length}`,
          version: '2',
          rotated_at: '2026-12-13T11:30:00Z',
          health: 'ok',
        };
        const idx = secrets.findIndex((s) => s.name === created.name);
        if (idx >= 0) {
          secrets[idx] = created;
        } else {
          secrets.push(created);
        }
        return new Response(JSON.stringify(created), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ detail: 'not found' }), { status: 404 });
    };

    const view = renderWithAuth({
      permissions: ALL_PLATFORM_PERMS,
      customFetch,
      children: <PlatformSecretsPage />,
    });

    expect(await screen.findByTestId('platform-secrets-catalog')).toBeInTheDocument();

    // Finding #5: seeded pending_ref without external fallback shows Pending (not Configured)
    // and is excluded from totalKnownConfigured (only GEMINI_API_KEY via external GSM counts = 1 / 20).
    expect(screen.getByTestId('platform-secret-status-XAI_API_KEY')).toHaveTextContent('Pending');
    expect(screen.getByTestId('platform-secret-status-GEMINI_API_KEY')).toHaveTextContent('External / GSM');
    expect(screen.getByText('1 / 20 configured')).toBeInTheDocument();
    expect(screen.getByTestId('platform-secret-row-plat-sec-bifrost-gemini-aistudio')).not.toHaveTextContent(
      'active KMS vault value overrides at runtime',
    );
    expect(screen.getByTestId('platform-secret-row-plat-sec-bifrost-gemini-aistudio')).toHaveTextContent(
      'KMS row is pending a sealed value',
    );

    // Finding #2: clicking Set on XAI_API_KEY pre-fills canonical S43 Bifrost vault name
    // `bifrost/xai/api_key` with service `bifrost` and displays vault path in card & popover.
    await user.click(screen.getByTestId('secret-info-trigger-XAI_API_KEY'));
    expect(screen.getByTestId('secret-info-popover-XAI_API_KEY')).toHaveTextContent('bifrost/xai/api_key');
    await user.keyboard('{Escape}');

    await user.click(screen.getByTestId('platform-secret-set-XAI_API_KEY'));
    expect(screen.getByTestId('platform-secret-name-input')).toHaveValue('bifrost/xai/api_key');
    expect(screen.getByTestId('platform-secret-provider-input')).toHaveValue('xai');
    await user.type(screen.getByTestId('platform-secret-value-input'), 'xai-test-key-never-leak');
    await user.click(screen.getByTestId('platform-secret-submit'));

    expect(await screen.findByTestId('platform-secret-banner')).toHaveTextContent('bifrost/xai/api_key');
    expect(capturedPosts[0]).toMatchObject({
      name: 'bifrost/xai/api_key',
      provider: 'xai',
      service: 'bifrost',
    });

    // Finding #6: clicking Set on a hugo-cloud known secret, then editing name to a custom secret
    // clears hidden service so stale `hugo-cloud` is not sent for custom secrets.
    await user.click(screen.getByTestId('platform-secret-set-KERNEL_API_KEY'));
    expect(screen.getByTestId('platform-secret-name-input')).toHaveValue('KERNEL_API_KEY');
    const nameInput = screen.getByTestId('platform-secret-name-input');
    await user.clear(nameInput);
    await user.type(nameInput, 'MY_CUSTOM_API_KEY');
    await user.type(screen.getByTestId('platform-secret-value-input'), 'custom-secret-val-1');
    await user.click(screen.getByTestId('platform-secret-submit'));

    await waitFor(() => {
      expect(capturedPosts).toHaveLength(2);
    });
    expect(capturedPosts[1]?.name).toBe('MY_CUSTOM_API_KEY');
    expect(capturedPosts[1]?.service).toBeUndefined();

    // Also verify Cancel + Create button clears stale service state.
    await user.click(screen.getByTestId('platform-secret-set-FLY_API_TOKEN'));
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    await user.click(screen.getByTestId('platform-secret-create'));
    expect(screen.getByTestId('platform-secret-name-input')).toHaveValue('');
    await user.type(screen.getByTestId('platform-secret-name-input'), 'ANOTHER_CUSTOM_KEY');
    await user.type(screen.getByTestId('platform-secret-value-input'), 'custom-secret-val-2');
    await user.click(screen.getByTestId('platform-secret-submit'));

    await waitFor(() => {
      expect(capturedPosts).toHaveLength(3);
    });
    expect(capturedPosts[2]?.name).toBe('ANOTHER_CUSTOM_KEY');
    expect(capturedPosts[2]?.service).toBeUndefined();

    view.unmount();
  });
});
