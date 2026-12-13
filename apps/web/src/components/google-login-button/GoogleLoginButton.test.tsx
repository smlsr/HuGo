import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { GoogleLoginButton, buildGoogleStartUrl } from './GoogleLoginButton';
import type { PublicAuthProviderList } from './GoogleLoginButton';

afterEach(() => {
  cleanup();
});

function mockJsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('GoogleLoginButton (CAP-AUTH-GMAIL-JIT)', () => {
  it('TestAC4: fetches /api/v1/auth/providers, renders [data-testid="login-google"], navigates with return_to, and leaks no secret_ref', async () => {
    const user = userEvent.setup();
    const payload: PublicAuthProviderList = {
      items: [
        {
          idp: 'google',
          display_name: 'Continue with Google',
          provider_preset: 'google',
          jit_provision: true,
          start_url: '/api/v1/auth/sso/start?idp=google',
        },
        {
          idp: 'fake',
          display_name: 'Continue with Demo SSO',
          provider_preset: 'fake',
          jit_provision: false,
          start_url: '/api/v1/auth/sso/start?idp=fake',
        },
      ],
    };

    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(mockJsonResponse(payload));
    const navigated: string[] = [];

    const { container } = render(
      <GoogleLoginButton
        returnTo="https://hugo.localtest.me/"
        fetchImpl={fetchMock}
        onNavigate={(url) => {
          navigated.push(url);
        }}
        isOnline={true}
      />,
    );

    const button = await screen.findByTestId('login-google');
    expect(button).toHaveTextContent('Continue with Google');
    expect(screen.getByText('Google OIDC ready')).toBeInTheDocument();
    expect(screen.getByText('New accounts supported')).toBeInTheDocument();
    expect(container.innerHTML).not.toContain('secret_ref');
    expect(container.innerHTML).not.toContain('client_secret');

    await user.click(button);

    expect(navigated).toEqual([
      '/api/v1/auth/sso/start?idp=google&return_to=https%3A%2F%2Fhugo.localtest.me%2F',
    ]);
    expect(screen.getByText('Redirecting to Google')).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/auth/providers', {
      method: 'GET',
      headers: { Accept: 'application/json' },
    });
  });

  it('renders loading, empty, error with working retry, and offline states with text labels', async () => {
    const user = userEvent.setup();

    // 1. Loading state while fetch is pending.
    let resolveFetch: ((res: Response) => void) | undefined;
    const pendingFetch = vi.fn<typeof fetch>(
      () =>
        new Promise<Response>((resolve) => {
          resolveFetch = resolve;
        }),
    );

    const { rerender } = render(
      <GoogleLoginButton fetchImpl={pendingFetch} isOnline={true} />,
    );
    expect(screen.getByText('Loading')).toBeInTheDocument();

    // 2. Empty state when no Google preset is enabled.
    resolveFetch?.(
      mockJsonResponse({
        items: [
          {
            idp: 'okta',
            display_name: 'Continue with Okta',
            provider_preset: 'okta',
            jit_provision: false,
            start_url: '/api/v1/auth/sso/start?idp=okta',
          },
        ],
      }),
    );
    expect(await screen.findByText('Google sign-in is not configured')).toBeInTheDocument();
    expect(screen.queryByTestId('login-google')).not.toBeInTheDocument();

    // 3. Offline state shows visible Offline status label.
    rerender(<GoogleLoginButton fetchImpl={pendingFetch} isOnline={false} />);
    expect(screen.getByText('Offline')).toBeInTheDocument();

    // 4. Error state with retry recovery to Ready state.
    cleanup();
    const flakyFetch = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(mockJsonResponse({ detail: 'boom' }, 503))
      .mockResolvedValueOnce(
        mockJsonResponse({
          items: [
            {
              idp: 'google',
              display_name: 'Continue with Google',
              provider_preset: 'google',
              jit_provision: true,
              start_url: '/api/v1/auth/sso/start?idp=google',
            },
          ],
        }),
      );

    render(
      <GoogleLoginButton
        accountSlug="acme"
        fetchImpl={flakyFetch}
        isOnline={true}
        onNavigate={() => {}}
      />,
    );

    expect(await screen.findByText('Error')).toBeInTheDocument();
    const retryBtn = screen.getByTestId('login-google-retry');
    await user.click(retryBtn);

    await waitFor(() => {
      expect(screen.getByTestId('login-google')).toBeInTheDocument();
    });
    expect(flakyFetch).toHaveBeenNthCalledWith(1, '/api/v1/auth/providers?account_slug=acme', {
      method: 'GET',
      headers: { Accept: 'application/json' },
    });
  });

  it('rejects non-relative or protocol-relative start_url values', () => {
    expect(buildGoogleStartUrl('https://evil.example/phish', 'https://hugo.localtest.me/')).toBeNull();
    expect(buildGoogleStartUrl('//evil.example/phish', 'https://hugo.localtest.me/')).toBeNull();
    expect(
      buildGoogleStartUrl('/api/v1/auth/sso/start?idp=google', 'https://hugo.localtest.me/'),
    ).toBe('/api/v1/auth/sso/start?idp=google&return_to=https%3A%2F%2Fhugo.localtest.me%2F');
  });
});
