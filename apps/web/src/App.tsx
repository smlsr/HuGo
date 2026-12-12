import { useMemo } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  Link,
  Outlet,
  RouterProvider,
  createBrowserHistory,
  createRootRoute,
  createRoute,
  createRouter,
  type RouterHistory,
} from '@tanstack/react-router';
import { VersionFooter } from './components/VersionFooter';
import {
  UI_BUILD_INFO,
  type FleetHealthClient,
  type UiBuildInfo,
} from './lib/buildinfo';
import { HealthPage } from './pages/HealthPage';

export interface AppProps {
  buildInfo?: UiBuildInfo;
  client?: FleetHealthClient;
  history?: RouterHistory;
  queryClient?: QueryClient;
}

function HomePage({
  buildInfo,
  client,
}: {
  buildInfo: UiBuildInfo;
  client?: FleetHealthClient;
}) {
  return (
    <main className="mx-auto max-w-4xl px-6 py-12 text-slate-100">
      <div className="flex items-center gap-3">
        <img
          src="/hugo-lockup-dark.svg"
          alt="HuGo — HUMANIFYOS"
          data-testid="brand-lockup"
          className="h-12 w-auto"
        />
        <h1 className="sr-only">HUGO</h1>
      </div>
      <p className="mt-4 text-sm text-slate-400">
        Web workspace initialized with build-time version stamping.
      </p>
      <div className="mt-6">
        <Link
          to="/health"
          className="inline-flex items-center rounded-lg border border-slate-700 bg-slate-800 px-4 py-2 text-sm font-medium text-slate-100 hover:bg-slate-700"
        >
          Open System Health
        </Link>
      </div>
      <VersionFooter buildInfo={buildInfo} client={client} />
    </main>
  );
}

function buildRouter(
  buildInfo: UiBuildInfo,
  client: FleetHealthClient | undefined,
  history: RouterHistory | undefined,
) {
  const rootRoute = createRootRoute({
    component: () => (
      <div className="min-h-screen bg-slate-950 text-slate-100">
        <Outlet />
      </div>
    ),
  });

  const indexRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/',
    component: () => <HomePage buildInfo={buildInfo} client={client} />,
  });

  const healthRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/health',
    component: () => <HealthPage buildInfo={buildInfo} client={client} />,
  });

  const routeTree = rootRoute.addChildren([indexRoute, healthRoute]);

  return createRouter({
    routeTree,
    history: history ?? createBrowserHistory(),
    defaultNotFoundComponent: () => <HomePage buildInfo={buildInfo} client={client} />,
  });
}

export function App({
  buildInfo = UI_BUILD_INFO,
  client,
  history,
  queryClient: externalQueryClient,
}: AppProps) {
  const queryClient = useMemo(
    () =>
      externalQueryClient ??
      new QueryClient({
        defaultOptions: {
          queries: {
            retry: false,
          },
        },
      }),
    [externalQueryClient],
  );

  const router = useMemo(
    () => buildRouter(buildInfo, client, history),
    [buildInfo, client, history],
  );

  return (
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
}

export default App;
