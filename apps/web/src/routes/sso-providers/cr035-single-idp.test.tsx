import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiClientProvider, createHugoApiClient } from '../../app/api';
import { AuthProvider, createAuthController, toPermissionSet } from '../../app/auth';
import { SsoProvidersRoute } from './route';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

afterEach(() => {
  cleanup();
});

describe('CR-035 AC5 S26 Single Active IdP Per Organization', () => {
  it('shows active IdP banner and atomically switches active IdP via sso-activate-<id>', async () => {
    const user = userEvent.setup();
    let providers = [
      {
        id: 'prov_fake',
        idp: 'fake',
        issuer: 'https://fake.idp.test',
        client_id: 'hugo-web',
        redirect_uris: ['https://hugo.localtest.me/api/v1/auth/sso/callback'],
        enabled: true,
      },
      {
        id: 'prov_okta',
        idp: 'okta',
        issuer: 'https://acme.okta.com/oauth2/default',
        client_id: 'hugo-okta',
        redirect_uris: ['https://hugo.localtest.me/api/v1/auth/sso/callback'],
        enabled: false,
      },
    ];

    const bundle = createHugoApiClient({
      allowCookieRefresh: false,
      fetch: async (req) => {
        const url = new URL(req.url, 'http://localhost');
        if (url.pathname === '/api/v1/oidc-providers' && req.method === 'GET') {
          return jsonResponse({ items: providers });
        }
        if (url.pathname === '/api/v1/oidc-providers/prov_okta/activate' && req.method === 'POST') {
          providers = providers.map((p) => ({
            ...p,
            enabled: p.id === 'prov_okta',
          }));
          return jsonResponse({
            provider: providers[1],
            deactivated_ids: ['prov_fake'],
          });
        }
        return jsonResponse({}, 404);
      },
    });

    const auth = createAuthController({
      apiClient: bundle.client,
      tokenStore: bundle.tokenStore,
      initialState: {
        status: 'authenticated',
        permissionsLoaded: true,
        permissions: toPermissionSet([{ obj: 'oidc_provider', act: 'admin' }]),
        user: { id: 'usr_1', email: 'owner@acme.test', name: 'Alice Owner' },
      },
    });

    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })}
      >
        <ApiClientProvider bundle={bundle}>
          <AuthProvider controller={auth}>
            <SsoProvidersRoute />
          </AuthProvider>
        </ApiClientProvider>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('sso-single-idp-banner')).toHaveTextContent('fake');
      expect(screen.getByTestId('sso-activate-prov_okta')).toBeInTheDocument();
    });

    await user.click(screen.getByTestId('sso-activate-prov_okta'));

    await waitFor(() => {
      expect(screen.getByTestId('sso-single-idp-banner')).toHaveTextContent('okta');
      expect(screen.getByTestId('oidc-status-banner')).toHaveTextContent('automatically deactivated 1 previous provider');
      expect(screen.getByTestId('sso-activate-prov_fake')).toBeInTheDocument();
    });
  });
});
