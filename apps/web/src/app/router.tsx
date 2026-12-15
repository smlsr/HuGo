import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
  type ReactNode,
} from 'react';
import { QueryClient, QueryClientProvider, useQueryClient } from '@tanstack/react-query';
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
  DialogContent,
  DialogRoot,
  DialogTrigger,
  Input,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../components/ui';
import { UI_BUILD_INFO, type UiBuildInfo } from '../lib/buildinfo';
import {
  ApiClientProvider,
  createHugoApiClient,
  createMemoryTokenStore,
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
  WEB_SCREEN_ROUTES,
  type ScreenId,
  type ScreenRouteDefinition,
  type ShellTheme,
} from './routes';
import { VersionFooter } from './VersionFooter';
import { AccountSettingsRoute } from '../routes/account-settings';
import { ApprovalCardsRoute } from '../routes/approval-cards/route';
import { ApprovalsInboxRoute } from '../routes/approvals-inbox/route';
import { AssignmentsPage } from '../routes/assignments';
import { AuditRoute } from '../routes/audit';
import {
  AuthAppCompletePage,
  captureHandoffKeyFromFragment,
  isValidHandoffId,
  rememberPendingHandoff,
  takePendingHandoff,
} from '../routes/auth-app-complete';
import { BillingRoute } from '../routes/billing';
import { BotPanelRoute } from '../routes/bot-panel';
import { BrowserBackendsPage } from '../routes/browser-backends';
import { ByokModelsRoute } from '../routes/byok';
import { ChannelRouterEntry } from '../routes/channels/route';
import { ChatRoute } from '../routes/chat';
import { CompanionsRoute } from '../routes/companions/route';
import { CreateBotRoute } from '../routes/create-bot';
import { CredentialsPage } from '../routes/credentials';
import { DeviceLinkRoute } from '../routes/device-link/route';
import { DevicesRoute } from '../routes/devices/route';
import { DeviceDetailsRoute } from '../routes/devices/details';
import { HealthRoute } from '../routes/health';
import { IntegrationsScreen } from '../routes/integrations/route';
import { PlatformJevRoutingRoute, TeamJevRoutingRoute } from '../routes/jev-routing';
import { KnowledgePage } from '../routes/knowledge';
import { LiveComputerRoute } from '../routes/live-computer/route';
import {
  LoginRoute,
  sanitizeHandoffId,
  takePendingLoginReturnPath,
} from '../routes/login';
import { McpServersRoute } from '../routes/mcp-servers/route';
import { MemoryRoute } from '../routes/memory/route';
import { ModelProfilesScreen } from '../routes/model-profiles/route';
import { ModelsRoute } from '../routes/models/route';
import { OperatorRoute } from '../routes/operator/route';
import { OrgMembersRoute } from '../routes/org-members/route';
import { PlanLimitsRoute } from '../routes/plan-limits';
import {
  PlatformAdminsPage,
  PlatformBifrostPage,
  PlatformMaintenancePage,
  PlatformModelsKeysPage,
  PlatformOrgsPage,
  PlatformOtelPage,
  PlatformPipelinePromptsPage,
  PlatformPlansPage,
  PlatformSecretsPage,
  PlatformUsersPage,
} from '../routes/platform-admin';
import { PluginsRoute } from '../routes/plugins/route';
import { PoliciesRoute } from '../routes/policies/route';
import { PortalTokenPoliciesPage } from '../routes/portal-token-policies';
import { PublisherRoute } from '../routes/publisher/route';
import { ResearchScreen } from '../routes/research/route';
import { RosterRoute } from '../routes/roster';
import { RoutinesRoute } from '../routes/routines/route';
import { SettingsProfileScreen } from '../routes/settings-profile';
import { SkillsRoute } from '../routes/skills/route';
import { SsoProvidersRoute } from '../routes/sso-providers/route';
import { StorageScreen } from '../routes/storage/route';
import { TeamInferenceRoute } from '../routes/team-inference';
import { TeamPermissionsRoute } from '../routes/team-permissions';
import { TeachRoute } from '../routes/teach/route';
import { TerminalFilesRoute } from '../routes/terminal-files/route';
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
import {
  RuntimeConnectivityBar,
  UserSettingsDrawer,
  WorkspaceModeSwitcher,
  computeEligibleModes,
  getModeLandingPath,
  getModeNavItems,
  getUserPrimaryNavItems,
  getUserSettingsNavItems,
  getWorkspaceModeMetadata,
  inferModeForPath,
  isUserSettingsPath,
  readStoredWorkspaceMode,
  useAccountContextQuery,
  useRuntimeConnectivity,
  useWorkspaceCapabilitiesQuery,
  writeStoredWorkspaceMode,
  type ModeNavItem,
  type WorkspaceMode,
} from '../shell';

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
  'S52',
  'S53',
  'S56',
  'S57',
  'S58',
  'S60',
  'S62',
]);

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
          {definition.id === 'S22' && (
            <Link
              to="/settings/profile"
              data-testid="settings-open-profile"
              className="hugo-focus-ring hugo-transition inline-flex items-center border text-sm font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
                paddingInline: '16px',
                paddingBlock: '6px',
              }}
            >
              Profile &amp; tokens
            </Link>
          )}
          {definition.id === 'S02' && (
            <PermissionGate require={{ obj: 'bot', act: 'write' }}>
              <Link
                to="/bots/new"
                data-testid="roster-new-bot"
                className="hugo-focus-ring hugo-transition inline-flex items-center border text-sm font-medium"
                style={{
                  borderColor: 'var(--hugo-identity-teal)',
                  backgroundColor: 'var(--hugo-identity-teal)',
                  color: 'var(--hugo-ink-inverse)',
                  borderRadius: 'var(--hugo-radius-md)',
                  paddingInline: '16px',
                  paddingBlock: '6px',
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

function DefaultProtectedScreen({
  definition,
  buildInfo,
  screens,
}: {
  definition: ScreenRouteDefinition;
  buildInfo: UiBuildInfo;
  screens?: ScreenOverrides;
}) {
  const navigate = useNavigate();
  const params = useParams({ strict: false }) as Record<string, string | undefined>;
  const { hash, searchStr } = useRouterState({
    select: (s) => ({
      hash: s.location.hash ?? '',
      searchStr: s.location.searchStr ?? '',
    }),
  });
  const { permissionsLoaded, hasAnyPermission, hasPermission } = usePermissions();

  const Custom = screens?.[definition.id];
  if (Custom) {
    return <Custom />;
  }

  // S17 (Models) evaluates its full multi-capability Casbin matrix internally
  // (including model_profile:read / model_policy:read viewer governance access
  // and shell-forbidden when all S17 capabilities are absent).
  if (definition.id === 'S17') {
    return <ModelsRoute />;
  }

  const normalizedHash = hash.replace(/^#/, '');
  const queryApprovalId = searchStr
    ? new URLSearchParams(searchStr).get('approvalId')?.trim() ?? ''
    : '';
  const isCardFragment =
    definition.id === 'S03' &&
    (normalizedHash === 'card' ||
      normalizedHash.startsWith('card=') ||
      normalizedHash.startsWith('card:') ||
      queryApprovalId !== '');

  const permitted = isCardFragment
    ? hasPermission('approval', 'read')
    : definition.requiredPermissions.length === 0 ||
      hasAnyPermission(definition.requiredPermissions);

  if (!permissionsLoaded && !definition.public) {
    return (
      <section data-testid={definition.testId} className="space-y-4">
        <ScreenState state="loading" />
      </section>
    );
  }

  if (permissionsLoaded && !permitted) {
    return (
      <section data-testid={definition.testId} className="space-y-4">
        <div data-testid="shell-forbidden">
          <ScreenState
            state="error"
            errorMessage={
              definition.id === 'S45'
                ? 'You do not have permission to view token policies.'
                : 'You do not have permission to view this screen.'
            }
          />
        </div>
      </section>
    );
  }

  switch (definition.id) {
    case 'S02':
      return <RosterRoute />;
    case 'S03':
      if (isCardFragment) {
        return (
          <section data-testid="screen-chat" className="space-y-4">
            <ApprovalCardsRoute />
          </section>
        );
      }
      return <ChatRoute />;
    case 'S05':
      return (
        <div className="space-y-6">
          <BotPanelRoute />
          {params.botId && (
            <BotIdentityPanel
              botId={params.botId}
              embedded
              onNavigatePeer={(id) =>
                void navigate({ to: '/bots/$botId/peer', params: { botId: id } })
              }
            />
          )}
        </div>
      );
    case 'S06':
      return <CreateBotRoute />;
    case 'S07':
      return <LiveComputerRoute />;
    case 'S08':
      return <TerminalFilesRoute />;
    case 'S09':
      return <TeachRoute />;
    case 'S10':
      return (
        <div className="space-y-6">
          <ApprovalsInboxRoute />
          <ApprovalsInboxWithPeers embedded />
        </div>
      );
    case 'S11':
      return (
        <div className="space-y-6">
          <RoutinesRoute />
          <RoutinesOutputBridge
            embedded
            onOpenRoutineOutput={(routineId, fireId) =>
              void navigate({
                to: '/routines/$routineId/runs/$fireId',
                params: { routineId, fireId },
              })
            }
          />
        </div>
      );
    case 'S12':
      return <SkillsRoute />;
    case 'S13':
      return <PluginsRoute />;
    case 'S14':
      return <McpServersRoute />;
    case 'S15':
      return <CompanionsRoute />;
    case 'S16':
      return <DevicesRoute />;
    case 'S59':
      return <DeviceDetailsRoute deviceId={params.deviceId!} />;
    case 'S18':
      return <MemoryRoute />;
    case 'S19':
      return <ChannelRouterEntry />;
    case 'S20':
      return <AuditRoute />;
    case 'S22':
      return <AccountSettingsRoute buildInfo={buildInfo} />;
    case 'S23':
      return <BillingRoute />;
    case 'S24':
      return <PlanLimitsRoute />;
    case 'S25':
      return <OrgMembersRoute />;
    case 'S26':
      return <SsoProvidersRoute />;
    case 'S27':
      return <PoliciesRoute />;
    case 'S28':
      return <PublisherRoute />;
    case 'S29':
      return <OperatorRoute />;
    case 'S30':
      return <DeviceLinkRoute />;
    case 'S35':
      return <ResearchScreen />;
    case 'S36':
      return <StorageScreen />;
    case 'S37':
      return <IntegrationsScreen />;
    case 'S38':
      return <ModelProfilesScreen initialTab="profiles" />;
    case 'S44':
      return <SettingsProfileScreen />;
    case 'S45':
      return <PortalTokenPoliciesPage />;
    case 'S46':
      return <PromptStudioScreen />;
    case 'S47':
      return (
        <BoardsScreen
          onNavigateTopic={(boardId, topicId) =>
            void navigate({
              to: '/boards/$boardId/topics/$topicId',
              params: { boardId, topicId },
            })
          }
        />
      );
    case 'S48':
      return <BoardTopicScreen boardId={params.boardId!} topicId={params.topicId!} />;
    case 'S49':
      return <AgentDmsScreen botId={params.botId!} />;
    case 'S50':
      return <KvCalendarScreen botId={params.botId!} />;
    case 'S51':
      return <RunTransferAttachmentsScreen runId={params.runId!} />;
    case 'S54':
      return <TeamInferenceRoute />;
    case 'S55':
      return <ByokModelsRoute />;
    case 'S61':
      return <TeamPermissionsRoute />;
    case 'S63':
      return <TeamJevRoutingRoute />;
    default:
      return <ShellScreenView definition={definition} />;
  }
}

function CommandPalette({
  items,
  onSelectItem,
}: {
  items: readonly ModeNavItem[];
  onSelectItem?: (item: ModeNavItem) => void;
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
        className="hugo-focus-ring hugo-transition inline-flex cursor-pointer items-center gap-2 border text-xs font-medium"
        style={{
          borderColor: 'var(--hugo-fill-border-strong)',
          backgroundColor: 'var(--hugo-fill-control)',
          color: 'var(--hugo-ink-primary)',
          borderRadius: 'var(--hugo-radius-md)',
          paddingInline: '14px',
          paddingBlock: '6px',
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
                      onSelectItem?.(item);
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

function ProtectedShellLayout({
  initialTheme = 'dark',
  buildInfo,
}: {
  initialTheme?: ShellTheme;
  buildInfo: UiBuildInfo;
}) {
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
  const [userSettingsOpen, setUserSettingsOpen] = useState(false);
  const isPrimaryUserRoute = (pathname: string): boolean => {
    if (!pathname || isUserSettingsPath(pathname)) return false;
    return inferModeForPath(pathname, ['user', 'org-admin', 'platform-admin'], 'user') === 'user';
  };
  const [userSettingsMode, setUserSettingsMode] = useState<boolean>(() =>
    isUserSettingsPath(locationInfo.pathname),
  );
  const lastPrimaryUserPathRef = useRef<string>(
    isPrimaryUserRoute(locationInfo.pathname) ? locationInfo.pathname : '/',
  );
  const prevUserPathRef = useRef<string>(locationInfo.pathname);

  const canReadAccount =
    auth.status === 'authenticated' &&
    auth.permissionsLoaded &&
    auth.hasPermission('account', 'read');
  const canReadPlatformAdmins =
    auth.status === 'authenticated' &&
    auth.permissionsLoaded &&
    auth.hasPermission('platform_admin', 'read');

  const accountContext = useAccountContextQuery({
    user: auth.user,
    canReadAccount,
    canReadPlatformAdmins,
    online,
  });

  const workspaceCapabilitiesQuery = useWorkspaceCapabilitiesQuery({
    userId: auth.user?.id,
    accountId: auth.user?.accountId,
    enabled:
      auth.status === 'authenticated' &&
      auth.permissionsLoaded &&
      auth.hasPermission('self', 'read') &&
      online,
  });
  const workspaceCapabilities = workspaceCapabilitiesQuery.data ?? null;

  const runtimeSummary = useRuntimeConnectivity();

  const eligibleModes = useMemo(
    () =>
      auth.permissionsLoaded
        ? computeEligibleModes(auth.hasAnyPermission, accountContext)
        : [],
    [auth.permissionsLoaded, auth.permissions, auth.hasAnyPermission, accountContext],
  );

  const [preferredMode, setPreferredMode] = useState<WorkspaceMode | null>(() =>
    readStoredWorkspaceMode(auth.user?.id),
  );
  const lastUserIdRef = useRef<string | undefined>(auth.user?.id);
  const lastSyncedPathRef = useRef<string | null>(null);

  const activeMode: WorkspaceMode = useMemo(() => {
    if (eligibleModes.length === 0) {
      return 'user';
    }
    if (preferredMode && eligibleModes.includes(preferredMode)) {
      return preferredMode;
    }
    const inferred = inferModeForPath(locationInfo.pathname, eligibleModes);
    if (inferred && eligibleModes.includes(inferred)) {
      return inferred;
    }
    if (eligibleModes.includes('user')) {
      return 'user';
    }
    return eligibleModes[0]!;
  }, [eligibleModes, preferredMode, locationInfo.pathname]);

  // Synchronize stored user mode preference and deep-link route mode in one
  // coordinated effect so auth recovery / user switches never clobber localStorage.
  useEffect(() => {
    const userChanged = lastUserIdRef.current !== auth.user?.id;
    let effectivePreferred = preferredMode;
    if (userChanged) {
      lastUserIdRef.current = auth.user?.id;
      lastSyncedPathRef.current = null;
      effectivePreferred = readStoredWorkspaceMode(auth.user?.id);
      setPreferredMode(effectivePreferred);
    }

    if (!auth.permissionsLoaded || eligibleModes.length === 0) return;

    const currentPath = locationInfo.pathname;
    const isFirstSync = lastSyncedPathRef.current === null;
    const pathChanged = !isFirstSync && lastSyncedPathRef.current !== currentPath;
    lastSyncedPathRef.current = currentPath;

    if (
      isFirstSync &&
      currentPath === '/' &&
      effectivePreferred &&
      eligibleModes.includes(effectivePreferred)
    ) {
      if (effectivePreferred !== 'user') {
        const target = getModeLandingPath(effectivePreferred, auth.hasAnyPermission);
        if (target !== '/' && target !== currentPath) {
          void navigate({ to: target, replace: true });
        }
      }
      return;
    }

    if (isFirstSync || pathChanged) {
      const currentModeForInfer =
        effectivePreferred && eligibleModes.includes(effectivePreferred)
          ? effectivePreferred
          : activeMode;
      const inferred = inferModeForPath(currentPath, eligibleModes, currentModeForInfer);
      if (inferred && inferred !== effectivePreferred && eligibleModes.includes(inferred)) {
        setPreferredMode(inferred);
      }
    }
  }, [
    auth.user?.id,
    auth.permissionsLoaded,
    eligibleModes,
    locationInfo.pathname,
    preferredMode,
    activeMode,
  ]);

  // Close User Mode Settings drawer & Settings Mode automatically if the user leaves User Mode.
  useEffect(() => {
    if (activeMode !== 'user') {
      if (userSettingsOpen) setUserSettingsOpen(false);
      if (userSettingsMode) setUserSettingsMode(false);
    }
  }, [activeMode, userSettingsOpen, userSettingsMode]);

  // Synchronize User Settings Mode with direct route navigation (e.g., deep links or browser Back).
  useEffect(() => {
    const prevPath = prevUserPathRef.current;
    prevUserPathRef.current = locationInfo.pathname;
    if (activeMode !== 'user') return;
    if (isUserSettingsPath(locationInfo.pathname)) {
      setUserSettingsMode(true);
    } else if (isPrimaryUserRoute(locationInfo.pathname)) {
      lastPrimaryUserPathRef.current = locationInfo.pathname || '/';
      if (prevPath !== locationInfo.pathname) {
        setUserSettingsMode(false);
      }
    }
  }, [activeMode, locationInfo.pathname]);

  const handleSelectMode = (mode: WorkspaceMode) => {
    if (!eligibleModes.includes(mode)) return;
    setPreferredMode(mode);
    writeStoredWorkspaceMode(auth.user?.id, mode);
    if (mode !== 'user') {
      setUserSettingsOpen(false);
      setUserSettingsMode(false);
    }
    const target = getModeLandingPath(mode, auth.hasAnyPermission);
    void navigate({ to: target });
  };

  useEffect(() => {
    if (typeof document !== 'undefined') {
      document.documentElement.dataset.theme = theme;
    }
  }, [theme]);

  useEffect(() => {
    if (typeof document === 'undefined' || typeof MutationObserver === 'undefined') return;
    const observer = new MutationObserver(() => {
      const current = document.documentElement.dataset.theme;
      if (current === 'dark' || current === 'light' || current === 'high-contrast') {
        setTheme((prev) => (prev === current ? prev : current));
      }
    });
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme'],
    });
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (auth.status === 'unauthenticated') {
      const safeRedirect =
        locationInfo.fullPath === '/' ? undefined : sanitizeRedirectPath(locationInfo.fullPath);
      void navigate({
        to: '/login',
        search: safeRedirect ? { redirect: safeRedirect } : {},
        replace: true,
      });
      return;
    }
    if (auth.status === 'authenticated' && locationInfo.pathname === '/') {
      const pendingReturn = takePendingLoginReturnPath();
      if (pendingReturn && pendingReturn !== '/') {
        if (pendingReturn.startsWith('/auth/app-complete')) {
          if (typeof window !== 'undefined') {
            window.location.assign(pendingReturn);
          }
          return;
        }
        try {
          const parsed = new URL(pendingReturn, 'http://localhost');
          const searchEntries = Object.fromEntries(parsed.searchParams.entries());
          const hashFragment = parsed.hash ? parsed.hash.slice(1) : undefined;
          void navigate({
            to: parsed.pathname,
            ...(Object.keys(searchEntries).length > 0 ? { search: searchEntries } : {}),
            ...(hashFragment ? { hash: hashFragment } : {}),
            replace: true,
          });
        } catch {
          void navigate({ to: '/', replace: true });
        }
      }
    }
  }, [auth.status, navigate, locationInfo.fullPath, locationInfo.pathname]);

  const activeModeNavItems = useMemo(
    () =>
      auth.permissionsLoaded
        ? getModeNavItems(activeMode, auth.hasAnyPermission)
        : [],
    [auth.permissionsLoaded, auth.permissions, activeMode, auth.hasAnyPermission],
  );

  const userPrimaryNavItems = useMemo(
    () =>
      auth.permissionsLoaded ? getUserPrimaryNavItems(auth.hasAnyPermission) : [],
    [auth.permissionsLoaded, auth.permissions, auth.hasAnyPermission],
  );

  const userSettingsNavItems = useMemo(
    () =>
      auth.permissionsLoaded
        ? getUserSettingsNavItems(auth.hasAnyPermission, accountContext, workspaceCapabilities)
        : [],
    [
      auth.permissionsLoaded,
      auth.permissions,
      auth.hasAnyPermission,
      accountContext,
      workspaceCapabilities,
    ],
  );

  const handleEnterUserSettingsMode = () => {
    setUserSettingsMode(true);
  };

  const handleExitUserSettingsMode = () => {
    setUserSettingsMode(false);
    setUserSettingsOpen(false);
    if (isUserSettingsPath(locationInfo.pathname)) {
      const candidate = lastPrimaryUserPathRef.current;
      const returnTarget = isPrimaryUserRoute(candidate) ? candidate : '/';
      void navigate({ to: returnTarget });
    }
  };

  const handleToggleUserSettingsGear = () => {
    if (userSettingsMode) {
      handleExitUserSettingsMode();
    } else {
      handleEnterUserSettingsMode();
    }
  };

  const commandPaletteItems = useMemo(() => {
    if (!auth.permissionsLoaded) return [];
    const seen = new Set<string>();
    const combined: ModeNavItem[] = [];
    for (const mode of eligibleModes) {
      const items =
        mode === 'user'
          ? [
              ...getUserPrimaryNavItems(auth.hasAnyPermission),
              ...getUserSettingsNavItems(
                auth.hasAnyPermission,
                accountContext,
                workspaceCapabilities,
              ).filter((item) => item.enabled),
            ]
          : getModeNavItems(mode, auth.hasAnyPermission);
      for (const item of items) {
        if (seen.has(item.id)) continue;
        seen.add(item.id);
        combined.push(item);
      }
    }
    return combined;
  }, [
    auth.permissionsLoaded,
    auth.permissions,
    eligibleModes,
    auth.hasAnyPermission,
    accountContext,
    workspaceCapabilities,
  ]);

  const activeModeMeta = getWorkspaceModeMetadata(activeMode);
  const modeContextSubtitle =
    activeMode === 'org-admin' && accountContext.orgName
      ? `${accountContext.orgName} · ${activeModeMeta.subtitle}`
      : activeModeMeta.subtitle;

  if (auth.status === 'unauthenticated') {
    return null;
  }

  return (
    <div
      data-testid="shell-root"
      data-workspace-mode={activeMode}
      className="flex flex-1 flex-col"
    >
      <div
        data-testid="shell-mode-accent"
        aria-hidden="true"
        className="h-1 w-full shrink-0"
        style={{ backgroundColor: activeModeMeta.accentVar }}
      />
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
            to={getModeLandingPath(activeMode, auth.hasAnyPermission)}
            data-testid="shell-brand"
            className="hugo-focus-ring inline-flex items-center gap-2 text-sm font-semibold tracking-tight"
            style={{ color: 'var(--hugo-ink-primary)' }}
          >
            <img
              src="/hugo-lockup-dark.svg"
              alt="HuGo"
              data-testid="brand-lockup"
              className="h-7 w-auto"
            />
            <span className="sr-only">HUGO</span>
          </Link>
          <span
            data-testid="shell-mode-badge"
            className="inline-flex items-center gap-1.5 border text-xs font-semibold uppercase tracking-wide"
            style={{
              borderRadius: 'var(--hugo-radius-pill)',
              paddingInline: '12px',
              paddingBlock: '3px',
              borderColor: activeModeMeta.accentVar,
              backgroundColor: activeModeMeta.surfaceTintVar,
              color: activeModeMeta.accentVar,
            }}
          >
            <span
              aria-hidden="true"
              className="inline-block h-1.5 w-1.5 rounded-full"
              style={{ backgroundColor: activeModeMeta.accentVar }}
            />
            {activeModeMeta.badgeText}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {!online && (
            <StatusPill data-testid="shell-offline-pill" tone="warn" label="Offline" />
          )}
          <RuntimeConnectivityBar summary={runtimeSummary} />
          <CommandPalette
            items={commandPaletteItems}
            onSelectItem={(item) => {
              if (item.mode !== activeMode && eligibleModes.includes(item.mode)) {
                setPreferredMode(item.mode);
                writeStoredWorkspaceMode(auth.user?.id, item.mode);
              }
            }}
          />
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
          <aside
            id="hugo-shell-nav"
            aria-label="Primary navigation"
            data-testid="shell-nav"
            data-mode={activeMode}
            data-settings-mode={activeMode === 'user' && userSettingsMode ? 'true' : 'false'}
            className="flex w-64 shrink-0 flex-col border-r"
            style={{
              borderColor: 'var(--hugo-fill-border)',
              backgroundColor: 'var(--hugo-surface-panel)',
            }}
          >
            <div
              data-testid="shell-mode-banner"
              className="border-b px-4 py-3"
              style={{
                borderColor: 'var(--hugo-fill-border)',
                borderLeft: `3px solid ${activeModeMeta.accentVar}`,
                backgroundColor: activeModeMeta.surfaceTintVar,
              }}
            >
              <div
                className="text-xs font-semibold uppercase tracking-wide"
                style={{ color: activeModeMeta.accentVar }}
              >
                {activeMode === 'user' && userSettingsMode
                  ? 'USER SETTINGS'
                  : activeModeMeta.badgeText}
              </div>
              <div
                className="mt-0.5 text-xs leading-snug"
                style={{ color: 'var(--hugo-ink-secondary)' }}
              >
                {activeMode === 'user' && userSettingsMode
                  ? 'Workspace Skills, Tools, Models & Preferences'
                  : modeContextSubtitle}
              </div>
            </div>

            <nav
              aria-label={
                activeMode === 'user' && userSettingsMode
                  ? 'User Settings navigation'
                  : `${activeModeMeta.label} navigation`
              }
              data-testid={
                activeMode === 'user' && userSettingsMode
                  ? 'shell-nav-user-settings'
                  : `shell-nav-${activeMode}`
              }
              className="flex-1 overflow-y-auto p-3"
            >
              {activeMode === 'user' && userSettingsMode ? (
                <div className="space-y-2">
                  <button
                    type="button"
                    data-testid="user-settings-back"
                    onClick={handleExitUserSettingsMode}
                    className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center gap-2 border text-left text-sm font-semibold"
                    style={{
                      borderRadius: 'var(--hugo-radius-sm)',
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-control)',
                      color: 'var(--hugo-ink-primary)',
                      paddingInline: '14px',
                      paddingBlock: '8px',
                    }}
                  >
                    <span aria-hidden="true">←</span>
                    <span>Back</span>
                  </button>

                  <ul className="m-0 list-none space-y-1 p-0">
                    {userSettingsNavItems.map((item) => {
                      const active = locationInfo.pathname === item.to;
                      if (!item.enabled) {
                        return (
                          <li key={item.id}>
                            <div
                              data-testid={item.testId}
                              data-team-disabled="true"
                              aria-disabled="true"
                              title={item.policyReason ?? 'Disabled by Team / Org Permissions'}
                              className="flex cursor-not-allowed items-center justify-between gap-2 px-2.5 py-1.5 text-sm font-medium opacity-55"
                              style={{
                                borderRadius: 'var(--hugo-radius-sm)',
                                color: 'var(--hugo-ink-muted)',
                              }}
                            >
                              <span className="truncate">{item.label}</span>
                              <span
                                className="shrink-0 rounded-full border text-[11px] font-medium"
                                style={{
                                  borderColor: 'var(--hugo-fill-border)',
                                  paddingInline: '10px',
                                  paddingBlock: '2px',
                                }}
                              >
                                Disabled
                              </span>
                            </div>
                          </li>
                        );
                      }
                      return (
                        <li key={item.id}>
                          <Link
                            to={item.to}
                            data-testid={item.testId}
                            data-team-policy={item.policyBadge === 'Team only' ? 'team-only' : undefined}
                            aria-current={active ? 'page' : undefined}
                            className="hugo-focus-ring hugo-transition flex items-center justify-between gap-2 px-2.5 py-1.5 text-sm font-medium"
                            style={{
                              borderRadius: 'var(--hugo-radius-sm)',
                              borderLeft: active
                                ? `2px solid ${activeModeMeta.accentVar}`
                                : '2px solid transparent',
                              backgroundColor: active
                                ? activeModeMeta.surfaceTintVar
                                : 'transparent',
                              color: active
                                ? 'var(--hugo-ink-primary)'
                                : 'var(--hugo-ink-secondary)',
                            }}
                          >
                            <span className="truncate">{item.label}</span>
                            {item.policyBadge === 'Team only' && (
                              <span
                                className="shrink-0 rounded-full border text-[11px] font-medium"
                                style={{
                                  borderColor: 'var(--hugo-fill-border-strong)',
                                  color: 'var(--hugo-ink-secondary)',
                                  paddingInline: '10px',
                                  paddingBlock: '2px',
                                }}
                              >
                                Team only
                              </span>
                            )}
                          </Link>
                        </li>
                      );
                    })}
                  </ul>

                  {workspaceCapabilities && !workspaceCapabilities.can_access_user_storage && (
                    <p
                      data-testid="user-settings-storage-org-note"
                      className="border-t pt-2 text-[11px] leading-snug"
                      style={{
                        borderColor: 'var(--hugo-fill-border)',
                        color: 'var(--hugo-ink-muted)',
                      }}
                    >
                      Organization storage is managed on the Team / Org Portal.
                    </p>
                  )}

                  <div
                    className="border-t pt-2"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <button
                      type="button"
                      data-testid="user-settings-quick-open"
                      onClick={() => setUserSettingsOpen(true)}
                      className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between border text-xs font-medium"
                      style={{
                        borderRadius: 'var(--hugo-radius-sm)',
                        borderColor: 'var(--hugo-fill-border)',
                        backgroundColor: 'var(--hugo-surface-card)',
                        color: 'var(--hugo-ink-secondary)',
                        paddingInline: '12px',
                        paddingBlock: '7px',
                      }}
                    >
                      <span>Quick Preferences &amp; Profile</span>
                    </button>
                  </div>
                </div>
              ) : activeMode === 'user' ? (
                <ul className="m-0 list-none space-y-1 p-0">
                  {userPrimaryNavItems.map((item) => {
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
                            borderLeft: active
                              ? `2px solid ${activeModeMeta.accentVar}`
                              : '2px solid transparent',
                            backgroundColor: active
                              ? activeModeMeta.surfaceTintVar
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
                  <li
                    className="mt-2 border-t pt-2"
                    style={{ borderColor: 'var(--hugo-fill-border)' }}
                  >
                    <button
                      type="button"
                      data-testid="nav-settings"
                      onClick={handleEnterUserSettingsMode}
                      className="hugo-focus-ring hugo-transition flex w-full cursor-pointer items-center justify-between border-0 bg-transparent text-left text-sm font-medium"
                      style={{
                        borderRadius: 'var(--hugo-radius-sm)',
                        color: 'var(--hugo-ink-secondary)',
                        paddingInline: '10px',
                        paddingBlock: '6px',
                      }}
                    >
                      <span>Settings</span>
                      <span aria-hidden="true">→</span>
                    </button>
                  </li>
                </ul>
              ) : (
                <ul className="m-0 list-none space-y-1 p-0">
                  {activeModeNavItems.map((item) => {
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
                            borderLeft: active
                              ? `2px solid ${activeModeMeta.accentVar}`
                              : '2px solid transparent',
                            backgroundColor: active
                              ? activeModeMeta.surfaceTintVar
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
              )}
            </nav>

            <WorkspaceModeSwitcher
              user={auth.user}
              accountContext={accountContext}
              activeMode={activeMode}
              eligibleModes={eligibleModes}
              onSelectMode={handleSelectMode}
              onOpenUserSettings={handleToggleUserSettingsGear}
              inUserSettingsMode={activeMode === 'user' && userSettingsMode}
            />
          </aside>
        )}

        <main data-testid="shell-main" className="flex-1 p-6">
          {auth.status === 'authenticated' && auth.user?.accountBlocked && (
            <div
              data-testid="shell-account-blocked-banner"
              role="alert"
              className="mb-4 flex flex-wrap items-center gap-3 border px-4 py-3 text-sm"
              style={{
                borderRadius: 'var(--hugo-radius-md)',
                borderColor: 'var(--hugo-status-error)',
                backgroundColor: 'var(--hugo-status-error-surface)',
                color: 'var(--hugo-ink-primary)',
              }}
            >
              <StatusPill tone="error" label="Blocked / Deactivated" />
              <span>
                This workspace is on the{' '}
                <strong>{auth.user.planName ?? 'Blocked / Deactivated'}</strong> plan. Bot runs,
                inference, and workspace mutations are disabled until a Platform Admin assigns an
                active plan. Profile, password settings, and sign-out remain available.
              </span>
            </div>
          )}
          {auth.status === 'authenticated' && activeModeMeta.contextNotice && (
            <div
              data-testid="shell-mode-context-notice"
              role="note"
              className="mb-4 border px-3 py-2 text-xs font-medium"
              style={{
                borderRadius: 'var(--hugo-radius-md)',
                borderColor: activeModeMeta.accentVar,
                backgroundColor: activeModeMeta.surfaceTintVar,
                color: 'var(--hugo-ink-primary)',
              }}
            >
              {activeModeMeta.contextNotice}
            </div>
          )}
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

      <UserSettingsDrawer
        open={userSettingsOpen && activeMode === 'user'}
        onOpenChange={setUserSettingsOpen}
        accountContext={accountContext}
        eligibleModes={eligibleModes}
        runtimeSummary={runtimeSummary}
        theme={theme}
        onCycleTheme={() => setTheme((prev) => nextTheme(prev))}
        buildInfo={buildInfo}
      />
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
    validateSearch: (
      search: Record<string, unknown>,
    ): {
      redirect?: string;
      handoff?: string;
      code?: string;
      state?: string;
      error?: string;
      choose_account?: string;
    } => {
      const handoff = isValidHandoffId(search.handoff)
        ? search.handoff.trim()
        : sanitizeHandoffId(search.handoff);
      const safe =
        sanitizeRedirectPath(search.redirect) ??
        (handoff ? `/auth/app-complete?handoff=${handoff}` : undefined);
      const code =
        typeof search.code === 'string' && search.code.trim() !== ''
          ? search.code
          : undefined;
      const state =
        typeof search.state === 'string' && search.state.trim() !== ''
          ? search.state
          : undefined;
      const error =
        typeof search.error === 'string' && search.error.trim() !== ''
          ? search.error
          : undefined;
      const chooseAccount =
        search.choose_account === '1' ||
        search.choose_account === 1 ||
        search.choose_account === true ||
        search.choose_account === 'true'
          ? '1'
          : undefined;
      return {
        ...(safe ? { redirect: safe } : {}),
        ...(handoff ? { handoff } : {}),
        ...(code ? { code } : {}),
        ...(state ? { state } : {}),
        ...(error ? { error } : {}),
        ...(chooseAccount ? { choose_account: chooseAccount } : {}),
      };
    },
    beforeLoad: async ({ context, search }) => {
      if (search.handoff) {
        captureHandoffKeyFromFragment();
        rememberPendingHandoff(search.handoff);
        const state = await context.auth.ensureLoaded();
        if (state.status === 'authenticated') {
          takePendingHandoff();
          throw redirect({
            to: '/auth/app-complete',
            search: { handoff: search.handoff },
          });
        }
      }
    },
    component: () => {
      const Custom = screens?.S01;
      return Custom ? <Custom /> : <LoginRoute />;
    },
  });

  const healthRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: '/health',
    component: () => {
      const Custom = screens?.S21;
      return Custom ? <Custom /> : <HealthRoute buildInfo={buildInfo} />;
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
      if (state.status === 'authenticated' && location.pathname !== '/auth/app-complete') {
        const pendingHandoff = takePendingHandoff();
        if (pendingHandoff) {
          throw redirect({
            to: '/auth/app-complete',
            search: { handoff: pendingHandoff },
          });
        }
      }
    },
    component: () => (
      <ProtectedShellLayout initialTheme={initialTheme} buildInfo={buildInfo} />
    ),
  });

  const protectedRoutes = WEB_SCREEN_ROUTES.filter(
    (def) => !def.public && !DEDICATED_CAPABILITY_SCREEN_IDS.has(def.id),
  ).map((def) =>
    createRoute({
      getParentRoute: () => protectedLayoutRoute,
      path: def.path,
      component: () => (
        <DefaultProtectedScreen
          definition={def}
          buildInfo={buildInfo}
          screens={screens}
        />
      ),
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
          {Custom ? <Custom /> : <HealthRoute buildInfo={buildInfo} />}
        </ScreenGate>
      );
    },
  });

  const authAppCompleteRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/auth/app-complete',
    validateSearch: (search: Record<string, unknown>): { handoff?: string; account_id?: string } => ({
      ...(typeof search.handoff === 'string' && search.handoff.trim() !== ''
        ? { handoff: search.handoff.trim() }
        : {}),
      ...(typeof search.account_id === 'string' && search.account_id.trim() !== ''
        ? { account_id: search.account_id.trim() }
        : {}),
    }),
    component: function AuthAppCompleteRouteComponent() {
      const navigate = useNavigate();
      const search = authAppCompleteRoute.useSearch();
      return (
        <AuthAppCompletePage
          handoffId={search.handoff}
          accountId={search.account_id}
          onReturnWeb={() => void navigate({ to: '/' })}
        />
      );
    },
  });

  // W17-WEB-07 capability & platform admin screens (S31–S34, S39–S43)
  const assignmentsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/assignments',
    component: () => {
      const Custom = screens?.S31;
      return Custom ? <Custom /> : <AssignmentsPage />;
    },
  });

  const credentialsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/credentials',
    component: () => {
      const Custom = screens?.S32;
      return Custom ? <Custom /> : <CredentialsPage />;
    },
  });

  const knowledgeRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/knowledge',
    component: () => {
      const Custom = screens?.S33;
      return Custom ? <Custom /> : <KnowledgePage mode="workspace" />;
    },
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
      const Custom = screens?.S34;
      if (Custom) return <Custom />;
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

  // S38 Org Model Governance & /model-profiles (Team BYOK & Personal BYOK) route aliases.
  const modelGovernanceRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/portal/model-governance',
    component: () => {
      const Custom = screens?.S38;
      return Custom ? <Custom /> : <ModelProfilesScreen initialTab="governance" />;
    },
  });

  const modelProfilesAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/model-profiles',
    component: () => {
      const Custom = screens?.S38;
      if (Custom) return <Custom />;
      return (
        <ScreenGate def={screenDef('S38')}>
          <ModelProfilesScreen initialTab="profiles" />
        </ScreenGate>
      );
    },
  });

  const platformMaintenanceRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/maintenance',
    component: () => {
      const Custom = screens?.S39;
      return Custom ? <Custom /> : <PlatformMaintenancePage />;
    },
  });

  const platformAdminsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/admins',
    component: () => {
      const Custom = screens?.S40;
      return Custom ? <Custom /> : <PlatformAdminsPage />;
    },
  });

  const platformSecretsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/secrets',
    component: () => {
      const Custom = screens?.S41;
      return Custom ? <Custom /> : <PlatformSecretsPage />;
    },
  });

  const platformSecretsAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/secrets',
    component: () => {
      const Custom = screens?.S41;
      return Custom ? <Custom /> : <PlatformSecretsPage />;
    },
  });

  const platformOtelRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/otel',
    component: () => {
      const Custom = screens?.S42;
      return Custom ? <Custom /> : <PlatformOtelPage />;
    },
  });

  const platformBifrostRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/bifrost',
    component: () => {
      const Custom = screens?.S43;
      return Custom ? <Custom /> : <PlatformBifrostPage />;
    },
  });

  const platformBifrostAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/bifrost',
    component: () => {
      const Custom = screens?.S43;
      return Custom ? <Custom /> : <PlatformBifrostPage />;
    },
  });

  const platformOrgsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/orgs',
    component: () => {
      const Custom = screens?.S52;
      return (
        <ScreenGate def={screenDef('S52')}>
          {Custom ? <Custom /> : <PlatformOrgsPage />}
        </ScreenGate>
      );
    },
  });

  const platformOrgsAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/orgs',
    component: () => {
      const Custom = screens?.S52;
      return (
        <ScreenGate def={screenDef('S52')}>
          {Custom ? <Custom /> : <PlatformOrgsPage />}
        </ScreenGate>
      );
    },
  });

  const platformUsersRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/users',
    component: () => {
      const Custom = screens?.S57;
      return (
        <ScreenGate def={screenDef('S57')}>
          {Custom ? <Custom /> : <PlatformUsersPage />}
        </ScreenGate>
      );
    },
  });

  const platformUsersAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/users',
    component: () => {
      const Custom = screens?.S57;
      return (
        <ScreenGate def={screenDef('S57')}>
          {Custom ? <Custom /> : <PlatformUsersPage />}
        </ScreenGate>
      );
    },
  });

  const platformModelsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/models',
    component: () => {
      const Custom = screens?.S58;
      return Custom ? <Custom /> : <PlatformModelsKeysPage />;
    },
  });

  const platformModelsAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/models',
    component: () => {
      const Custom = screens?.S58;
      return Custom ? <Custom /> : <PlatformModelsKeysPage />;
    },
  });

  const adminHealthShortAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/health',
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
          {Custom ? <Custom /> : <HealthRoute buildInfo={buildInfo} />}
        </ScreenGate>
      );
    },
  });

  const adminOperatorAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/operator',
    component: () => {
      const Custom = screens?.S29;
      return (
        <ScreenGate def={screenDef('S29')}>
          {Custom ? <Custom /> : <OperatorRoute />}
        </ScreenGate>
      );
    },
  });

  const platformAuditRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/audit',
    component: () => {
      const Custom = screens?.S53;
      return (
        <ScreenGate def={screenDef('S53')}>
          {Custom ? <Custom /> : <AuditRoute initialScope="platform" />}
        </ScreenGate>
      );
    },
  });

  const platformPlansRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/plans',
    component: () => {
      const Custom = screens?.S56;
      return Custom ? <Custom /> : <PlatformPlansPage />;
    },
  });

  const platformPlansAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/plans',
    component: () => {
      const Custom = screens?.S56;
      return Custom ? <Custom /> : <PlatformPlansPage />;
    },
  });

  const platformPipelinePromptsRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/pipeline-prompts',
    component: () => {
      const Custom = screens?.S60;
      return Custom ? <Custom /> : <PlatformPipelinePromptsPage />;
    },
  });

  const platformPipelinePromptsAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/pipeline-prompts',
    component: () => {
      const Custom = screens?.S60;
      return Custom ? <Custom /> : <PlatformPipelinePromptsPage />;
    },
  });

  const portalStorageRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/portal/storage',
    component: () => {
      const Custom = screens?.S36;
      return (
        <ScreenGate def={screenDef('S36')}>
          {Custom ? <Custom /> : <StorageScreen />}
        </ScreenGate>
      );
    },
  });

  const platformJevRoutingRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/platform/model-routing',
    component: () => {
      const Custom = screens?.S62;
      return (
        <ScreenGate def={screenDef('S62')}>
          {Custom ? <Custom /> : <PlatformJevRoutingRoute />}
        </ScreenGate>
      );
    },
  });

  const platformJevRoutingAdminAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/admin/jev-routing',
    component: () => {
      const Custom = screens?.S62;
      return (
        <ScreenGate def={screenDef('S62')}>
          {Custom ? <Custom /> : <PlatformJevRoutingRoute />}
        </ScreenGate>
      );
    },
  });

  const platformJevRoutingAliasRoute = createRoute({
    getParentRoute: () => protectedLayoutRoute,
    path: '/platform/model-routing',
    component: () => {
      const Custom = screens?.S62;
      return (
        <ScreenGate def={screenDef('S62')}>
          {Custom ? <Custom /> : <PlatformJevRoutingRoute />}
        </ScreenGate>
      );
    },
  });

  const routeTree = rootRoute.addChildren([
    loginRoute,
    healthRoute,
    protectedLayoutRoute.addChildren([
      ...protectedRoutes,
      ...collabAliasRoutes,
      adminHealthRoute,
      authAppCompleteRoute,
      assignmentsRoute,
      credentialsRoute,
      knowledgeRoute,
      portalKnowledgeRoute,
      portalStorageRoute,
      browserBackendsRoute,
      portalBrowserBackendsRoute,
      modelGovernanceRoute,
      modelProfilesAliasRoute,
      platformMaintenanceRoute,
      platformAdminsRoute,
      platformSecretsRoute,
      platformSecretsAliasRoute,
      platformOtelRoute,
      platformBifrostRoute,
      platformBifrostAliasRoute,
      platformOrgsRoute,
      platformOrgsAliasRoute,
      platformUsersRoute,
      platformUsersAliasRoute,
      platformModelsRoute,
      platformModelsAliasRoute,
      adminHealthShortAliasRoute,
      adminOperatorAliasRoute,
      platformAuditRoute,
      platformPlansRoute,
      platformPlansAliasRoute,
      platformPipelinePromptsRoute,
      platformPipelinePromptsAliasRoute,
      platformJevRoutingRoute,
      platformJevRoutingAdminAliasRoute,
      platformJevRoutingAliasRoute,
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

function SessionCacheGuard() {
  const auth = useAuth();
  const queryClient = useQueryClient();
  const lastSessionKeyRef = useRef<string>('');

  useEffect(() => {
    const nextKey =
      auth.status === 'authenticated' && auth.user?.id
        ? `${auth.user.id}:${auth.user.accountId ?? ''}`
        : '';
    if (lastSessionKeyRef.current !== '' && nextKey !== lastSessionKeyRef.current) {
      queryClient.clear();
    }
    lastSessionKeyRef.current = nextKey;
  }, [auth.status, auth.user?.id, auth.user?.accountId, queryClient]);

  return null;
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
          <SessionCacheGuard />
          <RouterProvider router={router} />
        </AuthProvider>
      </ApiClientProvider>
    </QueryClientProvider>
  );
}
