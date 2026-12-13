import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
} from 'react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import {
  Link,
  Outlet,
  RouterProvider,
  createBrowserHistory,
  createRootRouteWithContext,
  createRoute,
  createRouter,
  redirect,
  useNavigate,
  useRouterState,
  type RouterHistory,
} from '@tanstack/react-router';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  DialogContent,
  DialogRoot,
  DialogTrigger,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../components/ui';
import {
  FLEET_HEALTH_QUERY_KEY,
  UI_BUILD_INFO,
  isUnreachable,
  type UiBuildInfo,
} from '../lib/buildinfo';
import {
  ApiClientProvider,
  createHugoApiClient,
  createMemoryTokenStore,
  useApiClient,
  type ApiClient,
  type HugoApiClientOptions,
} from './api';
import {
  AuthProvider,
  PermissionGate,
  createAuthController,
  sanitizeRedirectPath,
  useAuth,
  useOnlineStatus,
  usePermissions,
  type AuthController,
  type AuthState,
} from './auth';
import {
  SHELL_NAV_ITEMS,
  WEB_SCREEN_ROUTES,
  type NavSection,
  type ScreenId,
  type ScreenRouteDefinition,
  type ShellTheme,
} from './routes';
import type { PermissionCheck } from './auth';
import { AssignmentsPage } from '../routes/assignments';
import { BrowserBackendsPage } from '../routes/browser-backends';
import { CredentialsPage } from '../routes/credentials';
import { KnowledgePage } from '../routes/knowledge';
import {
  PlatformAdminsPage,
  PlatformBifrostPage,
  PlatformMaintenancePage,
  PlatformOtelPage,
  PlatformSecretsPage,
} from '../routes/platform-admin';
import { VersionFooter, fetchFleetHealthFromApi } from './VersionFooter';

export {
  SHELL_NAV_ITEMS,
  WEB_SCREEN_ROUTES,
  type NavSection,
  type ScreenId,
  type ScreenRouteDefinition,
  type ShellNavItem,
  type ShellTheme,
} from './routes';

export type ScreenOverrides = Partial<Record<ScreenId, ComponentType>>;

export interface AppRouterContext {
  auth: AuthController;
  buildInfo: UiBuildInfo;
  screens?: ScreenOverrides;
  initialTheme?: ShellTheme;
  onReload?: () => void;
}

const THEME_ORDER: readonly ShellTheme[] = ['dark', 'light', 'high-contrast'] as const;

function nextTheme(current: ShellTheme): ShellTheme {
  const idx = THEME_ORDER.indexOf(current);
  return THEME_ORDER[(idx + 1) % THEME_ORDER.length] ?? 'dark';
}

function themeLabel(theme: ShellTheme): string {
  switch (theme) {
    case 'dark':
      return 'Dark';
    case 'light':
      return 'Light';
    case 'high-contrast':
      return 'High contrast';
    default: {
      const _exhaustive: never = theme;
      return _exhaustive;
    }
  }
}

function navSectionLabel(section: NavSection): string {
  switch (section) {
    case 'workspace':
      return 'Workspace';
    case 'portal':
      return 'Portal';
    case 'operator':
      return 'Operator';
    default: {
      const _exhaustive: never = section;
      return _exhaustive;
    }
  }
}

function statusPillToneForHealth(status: string): { tone: 'ok' | 'warn' | 'error'; label: string } {
  const normalized = status.toLowerCase();
  if (normalized === 'ok' || normalized === 'up' || normalized === 'ready') {
    return { tone: 'ok', label: 'UP' };
  }
  if (normalized === 'down') {
    return { tone: 'error', label: 'DOWN' };
  }
  return { tone: 'warn', label: status.toUpperCase() || 'DEGRADED' };
}

function ShellHealthView({ buildInfo }: { buildInfo: UiBuildInfo }) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const healthQuery = useQuery({
    queryKey: FLEET_HEALTH_QUERY_KEY,
    queryFn: ({ signal }) => fetchFleetHealthFromApi(api, signal),
    staleTime: 0,
  });

  const report = healthQuery.data;
  const unreachable = report !== undefined && isUnreachable(report);

  let lifecycle: ScreenLifecycleState = 'ready';
  if (healthQuery.isPending) {
    lifecycle = 'loading';
  } else if (!online && !report) {
    lifecycle = 'offline';
  }

  const fleetBadge = report
    ? report.allUp
      ? statusPillToneForHealth('up')
      : report.status === 'down'
        ? statusPillToneForHealth('down')
        : statusPillToneForHealth('degraded')
    : statusPillToneForHealth('down');

  return (
    <main data-testid="system-health-page" className="mx-auto w-full max-w-5xl space-y-4 p-6">
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 className="m-0 text-xl font-semibold">System Health &amp; Build Versions</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            Live linker build info (Major.Minor.Rel.Build.Hash), runtime status, and version alignment.
          </p>
        </div>
        <Button
          data-testid="system-health-refresh"
          disabled={healthQuery.isFetching}
          onClick={() => void healthQuery.refetch()}
        >
          {healthQuery.isFetching ? 'Refreshing…' : 'Refresh health'}
        </Button>
      </header>

      {!online && (
        <div data-testid="system-health-offline" role="status">
          <StatusPill tone="warn" label="Offline" />
        </div>
      )}

      <ScreenState state={lifecycle}>
        {report && (
          <div className="space-y-4">
            {unreachable && (
              <Card data-testid="system-health-unreachable" role="alert">
                <CardHeader>
                  <CardTitle>Backend unreachable</CardTitle>
                  <CardDescription>
                    The fleet report could not be fetched; services are shown as down until the API answers.
                  </CardDescription>
                </CardHeader>
              </Card>
            )}
            <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
              <Card data-testid="health-card-ui">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>Web UI Bundle</CardTitle>
                    <StatusPill tone="ok" label="UP" />
                  </div>
                  <CardDescription className="font-mono">{buildInfo.version}</CardDescription>
                </CardHeader>
              </Card>
              <Card data-testid="health-card-fleet">
                <CardHeader>
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle>Backend Fleet Reference</CardTitle>
                    <StatusPill tone={fleetBadge.tone} label={fleetBadge.label} />
                  </div>
                  <CardDescription className="font-mono">{report.version}</CardDescription>
                </CardHeader>
                <CardContent>
                  <span data-testid="health-card-fleet-summary" className="font-mono text-xs">
                    {report.upServices}/{report.totalServices} services up · {report.matchedServices}/
                    {report.totalServices} version-aligned
                  </span>
                </CardContent>
              </Card>
            </div>
          </div>
        )}
      </ScreenState>
    </main>
  );
}

function DefaultLoginScreen() {
  const online = useOnlineStatus();
  const state: ScreenLifecycleState = online ? 'ready' : 'offline';

  return (
    <main data-testid="screen-login" className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center p-6">
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-2">
            <CardTitle>Sign in to HUGO</CardTitle>
            <StatusPill tone={online ? 'info' : 'warn'} label={online ? 'Sign in required' : 'Offline'} />
          </div>
          <CardDescription>
            Choose an identity provider to sign in to your workspace.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <ScreenState state={state}>
            <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Sign in with your organization&apos;s SSO provider to continue.
            </p>
          </ScreenState>
        </CardContent>
      </Card>
    </main>
  );
}

export interface ShellScreenViewProps {
  definition: ScreenRouteDefinition;
  state?: ScreenLifecycleState;
  errorMessage?: string;
  onRetry?: () => void;
}

export function ShellScreenView({
  definition,
  state,
  errorMessage,
  onRetry,
}: ShellScreenViewProps) {
  const online = useOnlineStatus();
  const { permissionsLoaded, hasAnyPermission } = usePermissions();

  const permitted =
    definition.requiredPermissions.length === 0 ||
    hasAnyPermission(definition.requiredPermissions);

  let effectiveState: ScreenLifecycleState = state ?? (online ? 'ready' : 'offline');
  if (!permissionsLoaded && !definition.public) {
    effectiveState = 'loading';
  }

  if (permissionsLoaded && !permitted) {
    return (
      <section data-testid={definition.testId} className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view this screen."
          />
        </div>
      </section>
    );
  }

  return (
    <section data-testid={definition.testId} className="space-y-4">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="m-0 text-xl font-semibold">{definition.title}</h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
            {definition.description}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <StatusPill
            tone={online ? 'ok' : 'warn'}
            label={online ? 'Ready' : 'Offline'}
          />
          {definition.id === 'S02' && (
            <PermissionGate require={{ obj: 'bot', act: 'write' }}>
              <Link
                to="/bots/new"
                data-testid="roster-new-bot"
                className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-sm font-medium"
                style={{
                  borderColor: 'var(--hugo-identity-teal)',
                  backgroundColor: 'var(--hugo-identity-teal)',
                  color: 'var(--hugo-ink-inverse)',
                  borderRadius: 'var(--hugo-radius-md)',
                }}
              >
                New bot
              </Link>
            </PermissionGate>
          )}
        </div>
      </header>

      <ScreenState
        state={effectiveState}
        emptyTitle={`No ${definition.title.toLowerCase()} items yet`}
        errorMessage={errorMessage}
        onRetry={onRetry}
      >
        <Card>
          <CardContent>
            <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
              {definition.id} · {definition.title}
            </p>
          </CardContent>
        </Card>
      </ScreenState>
    </section>
  );
}

interface NavEntry {
  readonly id: string;
  readonly label: string;
  readonly to: string;
  readonly testId: string;
  readonly section: NavSection;
  readonly requiredPermissions: readonly PermissionCheck[];
}

const CAPABILITY_NAV_ITEMS: readonly NavEntry[] = [
  {
    id: 'assignments',
    label: 'Assignments',
    to: '/assignments',
    testId: 'nav-assignments',
    section: 'workspace',
    requiredPermissions: [{ obj: 'assignment', act: 'read' }],
  },
  {
    id: 'credentials',
    label: 'Credentials',
    to: '/credentials',
    testId: 'nav-credentials',
    section: 'workspace',
    requiredPermissions: [{ obj: 'credential', act: 'read' }],
  },
  {
    id: 'knowledge',
    label: 'Knowledge',
    to: '/knowledge',
    testId: 'nav-knowledge',
    section: 'workspace',
    requiredPermissions: [{ obj: 'knowledge', act: 'read' }],
  },
  {
    id: 'browser-backends',
    label: 'Browser Backends',
    to: '/browser-backends',
    testId: 'nav-browser-backends',
    section: 'workspace',
    requiredPermissions: [{ obj: 'browser_backend', act: 'read' }],
  },
  {
    id: 'portal-knowledge',
    label: 'Knowledge Governance',
    to: '/portal/knowledge',
    testId: 'nav-portal-knowledge',
    section: 'portal',
    requiredPermissions: [{ obj: 'knowledge', act: 'admin' }],
  },
  {
    id: 'portal-browser-backends',
    label: 'Browser Routing',
    to: '/portal/browser-backends',
    testId: 'nav-portal-browser-backends',
    section: 'portal',
    requiredPermissions: [
      { obj: 'browser_backend', act: 'admin' },
      { obj: 'browser_routing', act: 'admin' },
    ],
  },
  {
    id: 'platform-maintenance',
    label: 'Platform Maintenance',
    to: '/admin/platform/maintenance',
    testId: 'nav-platform-maintenance',
    section: 'operator',
    requiredPermissions: [{ obj: 'platform_maintenance', act: 'read' }],
  },
  {
    id: 'platform-admins',
    label: 'Platform Admins',
    to: '/admin/platform/admins',
    testId: 'nav-platform-admins',
    section: 'operator',
    requiredPermissions: [{ obj: 'platform_admin', act: 'read' }],
  },
  {
    id: 'platform-secrets',
    label: 'Platform Secrets',
    to: '/admin/platform/secrets',
    testId: 'nav-platform-secrets',
    section: 'operator',
    requiredPermissions: [{ obj: 'platform_secret', act: 'read' }],
  },
  {
    id: 'platform-otel',
    label: 'Platform OTel',
    to: '/admin/platform/otel',
    testId: 'nav-platform-otel',
    section: 'operator',
    requiredPermissions: [{ obj: 'platform_otel', act: 'read' }],
  },
  {
    id: 'platform-bifrost',
    label: 'Platform Bifrost',
    to: '/admin/platform/bifrost',
    testId: 'nav-platform-bifrost',
    section: 'operator',
    requiredPermissions: [{ obj: 'platform_bifrost', act: 'read' }],
  },
] as const;

const ALL_NAV_ITEMS: readonly NavEntry[] = [...SHELL_NAV_ITEMS, ...CAPABILITY_NAV_ITEMS];

function CommandPalette({
  items,
}: {
  items: readonly NavEntry[];
}) {
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter(
      (item) =>
        item.label.toLowerCase().includes(q) ||
        item.to.toLowerCase().includes(q),
    );
  }, [items, query]);

  return (
    <DialogRoot open={open} onOpenChange={setOpen}>
      <DialogTrigger
        data-testid="cmdk-open"
        className="hugo-focus-ring hugo-transition inline-flex cursor-pointer items-center gap-2 border px-3 py-1.5 text-xs font-medium"
        style={{
          borderColor: 'var(--hugo-fill-border-strong)',
          backgroundColor: 'var(--hugo-fill-control)',
          color: 'var(--hugo-ink-primary)',
          borderRadius: 'var(--hugo-radius-md)',
        }}
      >
        Command palette
      </DialogTrigger>
      <DialogContent title="Jump to screen" data-testid="cmdk-dialog">
        <div className="space-y-3">
          <Input
            data-testid="cmdk-input"
            placeholder="Filter screens…"
            aria-label="Filter screens"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          {filtered.length === 0 ? (
            <ScreenState state="empty" emptyTitle="No matching screens" />
          ) : (
            <ul className="m-0 list-none space-y-1 p-0" data-testid="cmdk-list">
              {filtered.map((item) => (
                <li key={item.id}>
                  <button
                    type="button"
                    data-testid={`cmdk-item-${item.id}`}
                    onClick={() => {
                      setOpen(false);
                      setQuery('');
                      void navigate({ to: item.to });
                    }}
                    className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between px-3 py-2 text-left text-sm"
                    style={{
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      color: 'var(--hugo-ink-primary)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    <span>{item.label}</span>
                    <span className="font-mono text-xs" style={{ color: 'var(--hugo-ink-muted)' }}>
                      {item.to}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </DialogContent>
    </DialogRoot>
  );
}

function ProtectedShellLayout({ initialTheme = 'dark' }: { initialTheme?: ShellTheme }) {
  const auth = useAuth();
  const online = useOnlineStatus();
  const navigate = useNavigate();
  const locationInfo = useRouterState({
    select: (s) => ({
      pathname: s.location.pathname,
      fullPath: `${s.location.pathname}${s.location.searchStr ?? ''}${s.location.hash ?? ''}`,
    }),
  });
  const [navOpen, setNavOpen] = useState(true);
  const [theme, setTheme] = useState<ShellTheme>(initialTheme);

  useEffect(() => {
    if (typeof document !== 'undefined') {
      document.documentElement.dataset.theme = theme;
    }
  }, [theme]);

  useEffect(() => {
    if (auth.status === 'unauthenticated') {
      const safeRedirect =
        locationInfo.fullPath === '/' ? undefined : sanitizeRedirectPath(locationInfo.fullPath);
      void navigate({
        to: '/login',
        search: safeRedirect ? { redirect: safeRedirect } : {},
        replace: true,
      });
    }
  }, [auth.status, navigate, locationInfo.fullPath]);

  const permittedNavItems = useMemo(
    () =>
      ALL_NAV_ITEMS.filter((item) =>
        auth.hasAnyPermission(item.requiredPermissions),
      ),
    [auth],
  );

  const navGroups = useMemo(() => {
    const sections: readonly NavSection[] = ['workspace', 'portal', 'operator'];
    return sections
      .map((section) => ({
        section,
        items: permittedNavItems.filter((item) => item.section === section),
      }))
      .filter((group) => group.items.length > 0);
  }, [permittedNavItems]);

  if (auth.status === 'unauthenticated') {
    return null;
  }

  return (
    <div className="flex flex-1 flex-col">
      <header
        data-testid="shell-header"
        className="flex flex-wrap items-center justify-between gap-3 border-b px-4 py-3"
        style={{
          borderColor: 'var(--hugo-fill-border)',
          backgroundColor: 'var(--hugo-surface-panel)',
        }}
      >
        <div className="flex items-center gap-3">
          <Button
            variant="ghost"
            size="sm"
            data-testid="shell-nav-toggle"
            aria-expanded={navOpen}
            aria-controls="hugo-shell-nav"
            onClick={() => setNavOpen((prev) => !prev)}
          >
            {navOpen ? 'Hide navigation' : 'Show navigation'}
          </Button>
          <Link
            to="/"
            data-testid="shell-brand"
            className="hugo-focus-ring text-sm font-semibold tracking-tight"
            style={{ color: 'var(--hugo-ink-primary)' }}
          >
            HUGO
          </Link>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {!online && (
            <StatusPill data-testid="shell-offline-pill" tone="warn" label="Offline" />
          )}
          <CommandPalette items={permittedNavItems} />
          <Button
            variant="outline"
            size="sm"
            data-testid="shell-theme-toggle"
            onClick={() => setTheme((prev) => nextTheme(prev))}
          >
            Theme: {themeLabel(theme)}
          </Button>
          <PermissionGate require={{ obj: 'self', act: 'write' }}>
            <Button
              variant="ghost"
              size="sm"
              data-testid="shell-logout"
              onClick={() => {
                void auth.logout().then(() => {
                  void navigate({ to: '/login', replace: true });
                });
              }}
            >
              Sign out
            </Button>
          </PermissionGate>
        </div>
      </header>

      <div className="flex flex-1">
        {navOpen && (
          <nav
            id="hugo-shell-nav"
            aria-label="Primary navigation"
            data-testid="shell-nav"
            className="w-56 shrink-0 space-y-4 border-r p-4"
            style={{
              borderColor: 'var(--hugo-fill-border)',
              backgroundColor: 'var(--hugo-surface-panel)',
            }}
          >
            {navGroups.map((group) => (
              <div key={group.section} data-testid={`shell-nav-${group.section}`}>
                <div
                  className="mb-1.5 px-2 text-xs font-semibold uppercase tracking-wide"
                  style={{ color: 'var(--hugo-ink-muted)' }}
                >
                  {navSectionLabel(group.section)}
                </div>
                <ul className="m-0 list-none space-y-1 p-0">
                  {group.items.map((item) => {
                    const active = locationInfo.pathname === item.to;
                    return (
                      <li key={item.id}>
                        <Link
                          to={item.to}
                          data-testid={item.testId}
                          aria-current={active ? 'page' : undefined}
                          className="hugo-focus-ring hugo-transition block px-2.5 py-1.5 text-sm font-medium"
                          style={{
                            borderRadius: 'var(--hugo-radius-sm)',
                            backgroundColor: active
                              ? 'var(--hugo-fill-control)'
                              : 'transparent',
                            color: active
                              ? 'var(--hugo-ink-primary)'
                              : 'var(--hugo-ink-secondary)',
                          }}
                        >
                          {item.label}
                        </Link>
                      </li>
                    );
                  })}
                </ul>
              </div>
            ))}
          </nav>
        )}

        <main data-testid="shell-main" className="flex-1 p-6">
          {auth.status === 'loading' && <ScreenState state="loading" />}
          {auth.status === 'offline' && <ScreenState state="offline" />}
          {auth.status === 'error' && (
            <ScreenState
              state="error"
              errorMessage={auth.errorMessage ?? 'Unable to verify session.'}
              onRetry={() => void auth.refreshAuth()}
              retryTestId="shell-auth-retry"
            />
          )}
          {auth.status === 'authenticated' && <Outlet />}
        </main>
      </div>
    </div>
  );
}

export interface CreateAppRouterOptions {
  auth: AuthController;
  buildInfo?: UiBuildInfo;
  screens?: ScreenOverrides;
  history?: RouterHistory;
  initialTheme?: ShellTheme;
  onReload?: () => void;
}

/**
 * Builds the TanStack Router instance covering every W screen in docs/spec/SCREENS.md
 * with the auth guard on all protected routes and persistent `VersionFooter` on all screens.
 */
export function createAppRouter({
  auth,
  buildInfo = UI_BUILD_INFO,
  screens,
  history,
  initialTheme = 'dark',
  onReload,
}: CreateAppRouterOptions) {
  const rootRoute = createRootRouteWithContext<AppRouterContext>()({
    component: () => (
      <div className="hugo-ui-root flex min-h-screen flex-col">
        <Outlet />
        <VersionFooter buildInfo={buildInfo} onReload={onReload} />
      </div>
    ),
  });

  const loginRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/login',
    validateSearch: (search: Record<string, unknown>): { redirect?: string } => {
      const safe = sanitizeRedirectPath(search.redirect);
      return safe ? { redirect: safe } : {};
    },
    component: () => {
      const Custom = screens?.S01;
      return Custom ? <Custom /> : <DefaultLoginScreen />;
    },
  });

  const healthRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/health',
    component: () => {
      const Custom = screens?.S21;
      return Custom ? <Custom /> : <ShellHealthView buildInfo={buildInfo} />;
    },
  });

  const protectedLayoutRoute = createRoute({
    getParentRoute: () => rootRoute,
    id: '_protected',
    beforeLoad: async ({ context, location }) => {
      const state = await context.auth.ensureLoaded();
      if (state.status === 'unauthenticated') {
        const rawTarget = `${location.pathname}${location.searchStr ?? ''}${location.hash ?? ''}`;
        const safeRedirect = rawTarget === '/' ? undefined : sanitizeRedirectPath(rawTarget);
        throw redirect({
          to: '/login',
          search: safeRedirect ? { redirect: safeRedirect } : {},
        });
      }
    },
    component: () => <ProtectedShellLayout initialTheme={initialTheme} />,
  });

  const DEDICATED_CAPABILITY_SCREEN_IDS = new Set<ScreenId>([
    'S31',
    'S32',
    'S33',
    'S34',
    'S39',
    'S40',
    'S41',
    'S42',
    'S43',
  ]);

  const protectedRoutes = WEB_SCREEN_ROUTES.filter(
    (def) => !def.public && !DEDICATED_CAPABILITY_SCREEN_IDS.has(def.id),
  ).map((def) =>
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: def.path,
      component: () => {
        const Custom = screens?.[def.id];
        return Custom ? <Custom /> : <ShellScreenView definition={def} />;
      },
    }),
  );

  // Admin System Health tab alias from VERSIONING.md §V5, gated by Casbin capabilities.
  const adminHealthRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/system/health',
    component: () => {
      const Custom = screens?.S21;
      return (
        <PermissionGate
          require={[
            { obj: 'audit', act: 'read' },
            { obj: 'platform', act: 'read' },
          ]}
          fallback={
            <section data-testid="system-health-page">
              <div data-testid="shell-forbidden">
                <ScreenState
                  state="error"
                  errorMessage="You do not have permission to view admin system health."
                />
              </div>
            </section>
          }
        >
          {Custom ? <Custom /> : <ShellHealthView buildInfo={buildInfo} />}
        </PermissionGate>
      );
    },
  });

  // W17-WEB-07 capability screens (S31, S32, S33, S34, S39-S43)
  const assignmentsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/assignments',
    component: () => <AssignmentsPage />,
  });

  const credentialsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/credentials',
    component: () => <CredentialsPage />,
  });

  const knowledgeRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/knowledge',
    component: () => <KnowledgePage mode="workspace" />,
  });

  const portalKnowledgeRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/portal/knowledge',
    component: function PortalKnowledgeRouteView() {
      const perms = usePermissions();
      if (!perms.permissionsLoaded) {
        return (
          <section data-testid="screen-portal-knowledge" className="space-y-4">
            <ScreenState state="loading" />
          </section>
        );
      }
      return (
        <PermissionGate
          require={{ obj: 'knowledge', act: 'admin' }}
          fallback={
            <section data-testid="screen-portal-knowledge" className="space-y-4">
              <div data-testid="shell-forbidden">
                <ScreenState
                  state="error"
                  errorMessage="Forbidden: knowledge:admin capability is required for Knowledge Governance."
                />
              </div>
            </section>
          }
        >
          <KnowledgePage mode="portal" />
        </PermissionGate>
      );
    },
  });

  const browserBackendsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/browser-backends',
    validateSearch: (search: Record<string, unknown>): { bot?: string } => ({
      bot: typeof search.bot === 'string' && search.bot.trim() ? search.bot.trim() : undefined,
    }),
    component: function BrowserBackendsRouteView() {
      const search = browserBackendsRoute.useSearch();
      return <BrowserBackendsPage mode="workspace" initialBotId={search.bot} />;
    },
  });

  const portalBrowserBackendsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/portal/browser-backends',
    validateSearch: (search: Record<string, unknown>): { bot?: string } => ({
      bot: typeof search.bot === 'string' && search.bot.trim() ? search.bot.trim() : undefined,
    }),
    component: function PortalBrowserBackendsRouteView() {
      const perms = usePermissions();
      const search = portalBrowserBackendsRoute.useSearch();
      if (!perms.permissionsLoaded) {
        return (
          <section data-testid="screen-portal-browser-backends" className="space-y-5">
            <ScreenState state="loading" />
          </section>
        );
      }
      return (
        <PermissionGate
          require={[
            { obj: 'browser_backend', act: 'admin' },
            { obj: 'browser_routing', act: 'admin' },
          ]}
          match="any"
          fallback={
            <section data-testid="screen-portal-browser-backends" className="space-y-5">
              <div data-testid="shell-forbidden">
                <ScreenState
                  state="error"
                  errorMessage="Forbidden: browser_backend:admin or browser_routing:admin capability is required."
                />
              </div>
            </section>
          }
        >
          <BrowserBackendsPage mode="portal" initialBotId={search.bot} />
        </PermissionGate>
      );
    },
  });

  const platformMaintenanceRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/maintenance',
    component: () => <PlatformMaintenancePage />,
  });

  const platformAdminsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/admins',
    component: () => <PlatformAdminsPage />,
  });

  const platformSecretsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/secrets',
    component: () => <PlatformSecretsPage />,
  });

  const platformOtelRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/otel',
    component: () => <PlatformOtelPage />,
  });

  const platformBifrostRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/bifrost',
    component: () => <PlatformBifrostPage />,
  });

  const routeTree = rootRoute.addChildren([
    loginRoute,
    healthRoute,
    protectedLayoutRoute.addChildren([
      ...protectedRoutes,
      adminHealthRoute,
      assignmentsRoute,
      credentialsRoute,
      knowledgeRoute,
      portalKnowledgeRoute,
      browserBackendsRoute,
      portalBrowserBackendsRoute,
      platformMaintenanceRoute,
      platformAdminsRoute,
      platformSecretsRoute,
      platformOtelRoute,
      platformBifrostRoute,
    ]),
  ]);

  return createRouter({
    routeTree,
    history: history ?? createBrowserHistory(),
    context: {
      auth,
      buildInfo,
      screens,
      initialTheme,
      onReload,
    },
    defaultNotFoundComponent: () => (
      <main data-testid="shell-not-found" className="mx-auto max-w-xl p-6">
        <ScreenState
          state="empty"
          emptyTitle="Page not found"
          emptyDescription="The requested route does not exist in HUGO."
        />
      </main>
    ),
  });
}

export interface WebAppShellProps {
  apiClient?: ApiClient;
  apiOptions?: HugoApiClientOptions;
  authController?: AuthController;
  initialAuthState?: Partial<AuthState>;
  buildInfo?: UiBuildInfo;
  queryClient?: QueryClient;
  history?: RouterHistory;
  screens?: ScreenOverrides;
  initialTheme?: ShellTheme;
  onReload?: () => void;
}

/**
 * Full web application shell wiring QueryClient, typed `@hugo/api-client-ts`
 * context with single-flight refresh, Casbin permissions AuthProvider, and
 * TanStack Router with auth guards and persistent `VersionFooter`.
 */
export function WebAppShell({
  apiClient: externalApiClient,
  apiOptions,
  authController: externalAuthController,
  initialAuthState,
  buildInfo = UI_BUILD_INFO,
  queryClient: externalQueryClient,
  history,
  screens,
  initialTheme = 'dark',
  onReload,
}: WebAppShellProps) {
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

  const [authHolder] = useState<{ current: AuthController | null }>(() => ({ current: null }));
  const onAuthFailureCallbackRef = useRef(apiOptions?.onAuthFailure);
  const onSessionRefreshedCallbackRef = useRef(apiOptions?.onSessionRefreshed);

  useEffect(() => {
    onAuthFailureCallbackRef.current = apiOptions?.onAuthFailure;
    onSessionRefreshedCallbackRef.current = apiOptions?.onSessionRefreshed;
  }, [apiOptions?.onAuthFailure, apiOptions?.onSessionRefreshed]);

  const baseUrl = apiOptions?.baseUrl;
  const customFetch = apiOptions?.fetch;
  const credentials = apiOptions?.credentials;
  const allowCookieRefresh = apiOptions?.allowCookieRefresh;

  const tokenStore = useMemo(
    () => apiOptions?.tokenStore ?? createMemoryTokenStore(),
    [apiOptions?.tokenStore],
  );

  const apiBundle = useMemo(() => {
    if (externalApiClient) {
      return null;
    }
    return createHugoApiClient({
      baseUrl,
      fetch: customFetch,
      credentials,
      allowCookieRefresh,
      tokenStore,
      onAuthFailure: () => {
        authHolder.current?.clearAuth();
        onAuthFailureCallbackRef.current?.();
      },
      onSessionRefreshed: (tokens) => onSessionRefreshedCallbackRef.current?.(tokens),
    });
  }, [
    externalApiClient,
    baseUrl,
    customFetch,
    credentials,
    allowCookieRefresh,
    tokenStore,
    authHolder,
  ]);

  const resolvedApiClient = externalApiClient ?? apiBundle!.client;

  const authController = useMemo(() => {
    const controller =
      externalAuthController ??
      createAuthController({
        apiClient: resolvedApiClient,
        tokenStore,
        initialState: initialAuthState,
      });
    authHolder.current = controller;
    return controller;
  }, [externalAuthController, resolvedApiClient, tokenStore, initialAuthState, authHolder]);

  const router = useMemo(
    () =>
      createAppRouter({
        auth: authController,
        buildInfo,
        screens,
        history,
        initialTheme,
        onReload,
      }),
    [authController, buildInfo, screens, history, initialTheme, onReload],
  );

  return (
    <QueryClientProvider client={queryClient}>
      <ApiClientProvider
        bundle={apiBundle ?? undefined}
        client={externalApiClient}
        options={
          externalApiClient
            ? {
                tokenStore,
                onAuthFailure: () => {
                  authController.clearAuth();
                  onAuthFailureCallbackRef.current?.();
                },
              }
            : undefined
        }
      >
        <AuthProvider controller={authController}>
          <RouterProvider router={router} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>
  );
}
