import { useMemo } from 'react';
import type { QueryClient } from '@tanstack/react-query';
import type { RouterHistory } from '@tanstack/react-router';
import {
  UI_BUILD_INFO,
  type FleetHealthClient,
  type UiBuildInfo,
} from './lib/buildinfo';
import { WebAppShell } from './app/router';
import type { HugoApiClientOptions } from './app/api';

export interface AppProps {
  buildInfo?: UiBuildInfo;
  client?: FleetHealthClient;
  history?: RouterHistory;
  queryClient?: QueryClient;
}

function createAppFetch(
  client?: FleetHealthClient,
): (input: Request) => Promise<Response> {
  return async (input: Request): Promise<Response> => {
    const parsed = new URL(input.url, 'http://localhost');

    if (client) {
      if (parsed.pathname === '/api/v1/healthz') {
        const result = await client.GET('/api/v1/healthz', {
          params: {
            query: {
              all: parsed.searchParams.get('all') === 'true',
            },
          },
          signal: input.signal,
        });
        if (result.response) {
          return result.response;
        }
        return new Response(
          result.data !== undefined ? JSON.stringify(result.data) : '',
          {
            status: result.data !== undefined ? 200 : 503,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }
      if (parsed.pathname === '/api/v1/me') {
        return new Response(
          JSON.stringify({ status: 401, code: 'invalid_credentials' }),
          {
            status: 401,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }
      if (parsed.pathname === '/api/v1/auth/providers') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
    }

    if (parsed.pathname === '/api/v1/healthz' && input.method === 'GET') {
      return globalThis.fetch(`${parsed.pathname}${parsed.search}`, {
        method: input.method,
        headers: input.headers,
        credentials: input.credentials,
        signal: input.signal,
      });
    }

    return globalThis.fetch(input);
  };
}

export function App({
  buildInfo = UI_BUILD_INFO,
  client,
  history,
  queryClient,
}: AppProps) {
  const apiOptions = useMemo<HugoApiClientOptions>(
    () => ({
      fetch: createAppFetch(client),
      ...(client ? { allowCookieRefresh: false } : {}),
    }),
    [client],
  );

  return (
    <WebAppShell
      buildInfo={buildInfo}
      apiOptions={apiOptions}
      history={history}
      queryClient={queryClient}
    />
  );
}

export default App;
