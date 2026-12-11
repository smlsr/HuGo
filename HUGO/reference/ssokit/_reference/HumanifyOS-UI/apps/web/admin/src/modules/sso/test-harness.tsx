// Test-only: mounts the SSO providers page on the admin app, the real http client and the msw data mode.
import { ADMIN_API_BASE } from '@hos/testing/admin';
import { createMemoryHistory, createRootRouteWithContext, createRoute, Outlet } from '@tanstack/react-router';
import { render } from '@testing-library/react';
import { createAdminApp } from '@/app/app';
import { meQuery } from '@/app/me';
import { AdminProviders } from '@/app/providers';
import type { RouterContext } from '@/app/root';
import { createAdminRouter } from '@/app/router';
import { snapshotFromState } from '@/lib/scope';
import { ToastHost } from '@/modules/shell/toast';
import { SsoProvidersPage } from './sso-page';

export function mountSso() {
  const app = createAdminApp({ config: { apiBase: ADMIN_API_BASE, tokenStub: false, strictContracts: true } });
  app.session.setToken('tok-adm-tenant');
  const root = createRootRouteWithContext<RouterContext>()({
    beforeLoad: async ({ context: { app: admin } }) => {
      const me = await admin.queryClient.ensureQueryData(meQuery(admin, null));
      admin.scope.set(snapshotFromState(me.scope));
    },
    component: () => (
      <>
        <Outlet />
        <ToastHost />
      </>
    ),
  });
  const page = createRoute({ getParentRoute: () => root, path: '/governance/sso', component: SsoProvidersPage });
  const directory = createRoute({
    getParentRoute: () => root,
    path: '/people/directory',
    component: () => <h1>Group to role mapping</h1>,
  });
  const router = createAdminRouter({
    app,
    history: createMemoryHistory({ initialEntries: ['/governance/sso'] }),
    routeTree: root.addChildren([page, directory]),
  });
  return { app, router, ...render(<AdminProviders app={app} router={router} />) };
}
