import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type ReactNode,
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
  useParams,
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
  type ShellNavItem,
  type ShellTheme,
} from './routes';
import { VersionFooter, fetchFleetHealthFromApi } from './VersionFooter';
import { PromptPackInspector, PromptStudioScreen } from '../routes/prompts';
import { BoardTopicScreen, BoardsScreen } from '../routes/boards';
import {
  AgentDmsScreen,
  ApprovalsInboxWithPeers,
  BotIdentityPanel,
} from '../routes/agent-dms';
import {
  KvCalendarScreen,
  RoutinesOutputBridge,
  RunTransferAttachmentsScreen,
} from '../routes/kv-calendar';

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

function screenDef(id: ScreenId): ScreenRouteDefinition {
  const found = WEB_SCREEN_ROUTES.find((d) => d.id === id);
  if (!found) {
    throw new Error(`Missing ScreenRouteDefinition for ${id}`);
  }
  return found;
}

const PROMPT_PACK_SCREEN_DEF: Pick<
  ScreenRouteDefinition,
  'testId' | 'public' | 'requiredPermissions'
> = {
  testId: 'screen-prompt-pack',
  requiredPermissions: [{ obj: 'run', act: 'read' }],
};

/**
 * Loading-aware screen permission gate: shows loading while `!permissionsLoaded`,
 * shows `shell-forbidden` only after permissions load and fail, and otherwise
 * renders the screen content.
 */
export function ScreenGate({
  def,
  children,
}: {
  def: Pick<ScreenRouteDefinition, 'testId' | 'public' | 'requiredPermissions'>;
  children: ReactNode;
}) {
  const { permissionsLoaded, hasAnyPermission } = usePermissions();

  if (!permissionsLoaded && !def.public) {
    return (
      <section data-testid={def.testId} className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  const permitted =
    def.requiredPermissions.length === 0 || hasAnyPermission(def.requiredPermissions);

  if (!permitted) {
    return (
      <section data-testid={def.testId} className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage="You do not have permission to view this screen."
          />
        </div>
      </section>
    );
  }

  return <>{children}</>;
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

function CommandPalette({
  items,
}: {
  items: readonly ShellNavItem[];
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
      SHELL_NAV_ITEMS.filter((item) =>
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

  function renderDefaultScreen(def: ScreenRouteDefinition) {
    return function DefaultScreenRoute() {
      const Custom = screens?.[def.id];
      const navigate = useNavigate();
      const params = useParams({ strict: false }) as Record<string, string | undefined>;
      if (Custom) {
        return <Custom />;
      }
      switch (def.id) {
        case 'S05':
          return (
            <ScreenGate def={def}>
              <BotIdentityPanel
                botId={params.botId!}
                onNavigatePeer={(id) =>
                  void navigate({ to: '/bots/$botId/peer', params: { botId: id } })
                }
              />
            </ScreenGate>
          );
        case 'S10':
          return (
            <ScreenGate def={def}>
              <ApprovalsInboxWithPeers />
            </ScreenGate>
          );
        case 'S11':
          return (
            <ScreenGate def={def}>
              <RoutinesOutputBridge
                onOpenRoutineOutput={(routineId, fireId) =>
                  void navigate({
                    to: '/routines/$routineId/runs/$fireId',
                    params: { routineId, fireId },
                  })
                }
              />
            </ScreenGate>
          );
        case 'S46':
          return (
            <ScreenGate def={def}>
              <PromptStudioScreen />
            </ScreenGate>
          );
        case 'S47':
          return (
            <ScreenGate def={def}>
              <BoardsScreen
                onNavigateTopic={(boardId, topicId) =>
                  void navigate({
                    to: '/boards/$boardId/topics/$topicId',
                    params: { boardId, topicId },
                  })
                }
              />
            </ScreenGate>
          );
        case 'S48':
          return (
            <ScreenGate def={def}>
              <BoardTopicScreen
                boardId={params.boardId!}
                topicId={params.topicId!}
              />
            </ScreenGate>
          );
        case 'S49':
          return (
            <ScreenGate def={def}>
              <AgentDmsScreen botId={params.botId!} />
            </ScreenGate>
          );
        case 'S50':
          return (
            <ScreenGate def={def}>
              <KvCalendarScreen botId={params.botId!} />
            </ScreenGate>
          );
        case 'S51':
          return (
            <ScreenGate def={def}>
              <RunTransferAttachmentsScreen runId={params.runId!} />
            </ScreenGate>
          );
        default:
          return <ShellScreenView definition={def} />;
      }
    };
  }

  const protectedRoutes = WEB_SCREEN_ROUTES.filter((def) => !def.public).map((def) =>
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: def.path,
      component: renderDefaultScreen(def),
    }),
  );

  // Secondary sub-routes for CR-018 screens S46..S51 from docs/spec/SCREENS.md.
  const collabAliasRoutes = [
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/bots/$botId/prompts',
      component: () => {
        const Custom = screens?.S46;
        const params = useParams({ strict: false }) as Record<string, string | undefined>;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S46')}>
            <PromptStudioScreen initialBotId={params.botId!} initialScope="bot" />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/runs/$runId/prompt-pack',
      component: () => {
        const Custom = screens?.S46;
        const params = useParams({ strict: false }) as Record<string, string | undefined>;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={PROMPT_PACK_SCREEN_DEF}>
            <PromptPackInspector runId={params.runId!} />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/boards/$boardId',
      component: () => {
        const Custom = screens?.S47;
        const navigate = useNavigate();
        const params = useParams({ strict: false }) as Record<string, string | undefined>;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S47')}>
            <BoardsScreen
              initialBoardId={params.boardId!}
              onNavigateTopic={(boardId, topicId) =>
                void navigate({
                  to: '/boards/$boardId/topics/$topicId',
                  params: { boardId, topicId },
                })
              }
            />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/bots/$botId/dms/$dmId',
      component: () => {
        const Custom = screens?.S49;
        const params = useParams({ strict: false }) as Record<string, string | undefined>;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S49')}>
            <AgentDmsScreen botId={params.botId!} initialDmId={params.dmId!} />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/bots/$botId/peer',
      component: () => {
        const Custom = screens?.S49;
        const params = useParams({ strict: false }) as Record<string, string | undefined>;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S49')}>
            <AgentDmsScreen botId={params.botId!} initialFocus="peer" />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/settings/kv',
      component: () => {
        const Custom = screens?.S50;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S50')}>
            <KvCalendarScreen initialNamespace="account" />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/bots/$botId/calendar',
      component: () => {
        const Custom = screens?.S50;
        const params = useParams({ strict: false }) as Record<string, string | undefined>;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S50')}>
            <KvCalendarScreen botId={params.botId!} initialSection="calendar" />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/calendar',
      component: () => {
        const Custom = screens?.S50;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S50')}>
            <KvCalendarScreen initialSection="calendar" />
          </ScreenGate>
        );
      },
    }),
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: '/routines/$routineId/runs/$fireId',
      component: () => {
        const Custom = screens?.S51;
        const params = useParams({ strict: false }) as Record<string, string | undefined>;
        if (Custom) return <Custom />;
        return (
          <ScreenGate def={screenDef('S51')}>
            <RunTransferAttachmentsScreen
              routineId={params.routineId!}
              fireId={params.fireId!}
            />
          </ScreenGate>
        );
      },
    }),
  ];

  // Admin System Health tab alias from VERSIONING.md §V5, gated by Casbin capabilities.
  const adminHealthRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/system/health',
    component: () => {
      const Custom = screens?.S21;
      return (
        <ScreenGate
          def={{
            testId: 'system-health-page',
            requiredPermissions: [
              { obj: 'audit', act: 'read' },
              { obj: 'platform', act: 'read' },
            ],
          }}
        >
          {Custom ? <Custom /> : <ShellHealthView buildInfo={buildInfo} />}
        </ScreenGate>
      );
    },
  });

  const routeTree = rootRoute.addChildren([
    loginRoute,
    healthRoute,
    protectedLayoutRoute.addChildren([...protectedRoutes, ...collabAliasRoutes, adminHealthRoute]),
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
