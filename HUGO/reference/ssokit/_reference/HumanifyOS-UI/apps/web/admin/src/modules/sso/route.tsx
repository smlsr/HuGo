import { createRoute, type AnyRoute } from '@tanstack/react-router';
import { Route as rootRoute } from '@/routes/__root';
import { SsoProvidersPage } from './sso-page';

// `/governance/sso` lives in this module. The admin router attaches it. Group-to-role stays on /people/directory.
export const ssoRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/governance/sso',
  component: SsoProvidersPage,
});

export function attachSsoRoute<T extends { children?: unknown; _addFileChildren: (children: readonly AnyRoute[]) => unknown }>(tree: T): T {
  const raw = tree.children;
  const current: AnyRoute[] = Array.isArray(raw)
    ? raw
    : raw && typeof raw === 'object'
      ? Object.values(raw as Record<string, AnyRoute>)
      : [];
  if (current.includes(ssoRoute)) return tree;
  tree._addFileChildren([...current, ssoRoute]);
  return tree;
}
