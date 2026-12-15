import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import type { ApiClient, components } from '@hugo/api-client-ts';
import {
  createIdempotencyKey,
  useApiClient,
  useSessionTokenStore,
  type SessionTokens,
  type SessionTokenStore,
} from './api';

export type AuthStatus = 'loading' | 'authenticated' | 'unauthenticated' | 'error' | 'offline';

export interface PermissionCheck {
  readonly obj: string;
  readonly act: string;
}

export type UserMembershipSummary = components['schemas']['UserMembershipSummary'];

export interface AuthUser {
  readonly id: string;
  readonly email?: string;
  readonly name?: string;
  readonly accountId?: string;
  readonly accountSlug?: string;
  readonly accountName?: string;
  readonly accountKind?: 'personal' | 'org';
  readonly membershipStatus?: 'individual' | 'member';
  readonly membershipType?: 'individual' | 'member';
  readonly orgId?: string;
  readonly orgName?: string;
  readonly orgSlug?: string;
  readonly orgRole?: string;
  readonly planId?: string;
  readonly planName?: string;
  readonly accountBlocked?: boolean;
  readonly hasPassword?: boolean;
  readonly memberships?: readonly UserMembershipSummary[];
}

export interface AuthState {
  readonly status: AuthStatus;
  readonly user: AuthUser | null;
  readonly permissions: ReadonlySet<string>;
  readonly permissionsLoaded: boolean;
  readonly errorMessage?: string;
}

export function permissionKey(obj: string, act: string): string {
  return `${obj.trim()}:${act.trim()}`;
}

export function toPermissionSet(
  input: readonly PermissionCheck[] | ReadonlySet<string> | readonly string[],
): ReadonlySet<string> {
  if (input instanceof Set) {
    return new Set(input);
  }
  const out = new Set<string>();
  for (const item of input) {
    if (typeof item === 'string') {
      const trimmed = item.trim();
      if (trimmed.includes(':')) {
        out.add(trimmed);
      }
    } else if (item && typeof item === 'object' && 'obj' in item && 'act' in item) {
      const obj = item.obj.trim();
      const act = item.act.trim();
      if (obj !== '' && act !== '') {
        out.add(`${obj}:${act}`);
      }
    }
  }
  return out;
}

function readStringField(
  record: Record<string, unknown>,
  keys: readonly string[],
): string | undefined {
  for (const key of keys) {
    const val = record[key];
    if (typeof val === 'string' && val.trim() !== '') {
      return val.trim();
    }
  }
  return undefined;
}

/**
 * Extracts user identity from the generated `Me` response without inspecting or
 * branching on role strings (Casbin `getMyPermissions` is the sole authz source).
 */
export function parseAuthUser(me: components['schemas']['Me'] | undefined): AuthUser | null {
  if (!me || typeof me !== 'object') {
    return null;
  }
  const record = me as Record<string, unknown>;
  const id = readStringField(record, ['id', 'user_id', 'userId', 'sub']);
  const email = readStringField(record, ['email']);
  const name = readStringField(record, ['name', 'display_name', 'displayName']);
  const accountId = readStringField(record, ['account_id', 'accountId', 'acct', 'account']);
  const accountSlug = readStringField(record, ['account_slug', 'accountSlug', 'org_slug', 'orgSlug']);
  const accountName = readStringField(record, ['account_name', 'accountName', 'org_name', 'orgName']);
  const rawKind = readStringField(record, ['account_kind', 'accountKind', 'kind'])?.toLowerCase();
  const accountKind: 'personal' | 'org' | undefined =
    rawKind === 'personal' || rawKind === 'org' ? rawKind : undefined;
  const rawMembershipType = readStringField(record, ['membership_type', 'membershipType'])?.toLowerCase();
  const membershipType: 'individual' | 'member' | undefined =
    rawMembershipType === 'member' || rawMembershipType === 'individual'
      ? rawMembershipType
      : undefined;
  const rawMembership = readStringField(record, [
    'membership_status',
    'membershipStatus',
    'membership_type',
    'membershipType',
    'user_status',
    'userStatus',
  ])?.toLowerCase();
  const membershipStatus: 'individual' | 'member' | undefined =
    rawMembership === 'individual' || rawMembership === 'member'
      ? rawMembership
      : accountKind === 'personal'
        ? 'individual'
        : accountKind === 'org'
          ? 'member'
          : undefined;
  const orgId = readStringField(record, ['org_id', 'orgId']);
  const orgName = readStringField(record, ['org_name', 'orgName']);
  const orgSlug = readStringField(record, ['org_slug', 'orgSlug']);
  const orgRole = readStringField(record, ['org_role', 'orgRole']);
  const planId = readStringField(record, ['plan_id', 'planId']);
  const planName = readStringField(record, ['plan_name', 'planName']);
  const accountBlocked =
    typeof record.account_blocked === 'boolean'
      ? record.account_blocked
      : typeof record.accountBlocked === 'boolean'
        ? record.accountBlocked
        : planId?.toLowerCase() === 'blocked'
          ? true
          : undefined;
  const hasPassword =
    typeof record.has_password === 'boolean'
      ? record.has_password
      : typeof record.hasPassword === 'boolean'
        ? record.hasPassword
        : undefined;
  const memberships = Array.isArray(record.memberships)
    ? (record.memberships as UserMembershipSummary[])
    : undefined;

  if (!id && !email) {
    return null;
  }
  return {
    id: id ?? email ?? 'user',
    email,
    name,
    accountId,
    ...(accountSlug ? { accountSlug } : {}),
    ...(accountName ? { accountName } : {}),
    ...(accountKind ? { accountKind } : {}),
    ...(membershipStatus ? { membershipStatus } : {}),
    ...(membershipType ? { membershipType } : {}),
    ...(orgId ? { orgId } : {}),
    ...(orgName ? { orgName } : {}),
    ...(orgSlug ? { orgSlug } : {}),
    ...(orgRole ? { orgRole } : {}),
    ...(planId ? { planId } : {}),
    ...(planName ? { planName } : {}),
    ...(accountBlocked !== undefined ? { accountBlocked } : {}),
    ...(hasPassword !== undefined ? { hasPassword } : {}),
    ...(memberships ? { memberships } : {}),
  };
}

function collectPermissionsFromValue(value: unknown, out: Set<string>): void {
  if (Array.isArray(value)) {
    for (const entry of value) {
      if (typeof entry === 'string') {
        const trimmed = entry.trim();
        const sep = trimmed.indexOf(':');
        if (sep > 0 && sep < trimmed.length - 1) {
          out.add(trimmed);
        }
      } else if (entry && typeof entry === 'object' && !Array.isArray(entry)) {
        const rec = entry as Record<string, unknown>;
        const allowed = rec.allowed;
        if (allowed === false) {
          continue;
        }
        const obj = readStringField(rec, ['obj', 'object', 'resource']);
        const act = readStringField(rec, ['act', 'action']);
        if (obj && act) {
          out.add(`${obj}:${act}`);
        }
      }
    }
    return;
  }

  if (value && typeof value === 'object') {
    const rec = value as Record<string, unknown>;
    for (const [k, v] of Object.entries(rec)) {
      const key = k.trim();
      if (!key) continue;
      if (v === true && key.includes(':')) {
        out.add(key);
      } else if (Array.isArray(v)) {
        for (const act of v) {
          if (typeof act === 'string' && act.trim() !== '') {
            out.add(`${key}:${act.trim()}`);
          }
        }
      } else if (v && typeof v === 'object' && !Array.isArray(v)) {
        for (const [actKey, allowVal] of Object.entries(v as Record<string, unknown>)) {
          if (allowVal === true && actKey.trim() !== '') {
            out.add(`${key}:${actKey.trim()}`);
          }
        }
      }
    }
  }
}

/**
 * Normalizes `GET /api/v1/me/permissions` payloads into a canonical set of
 * `"<obj>:<act>"` capability strings.
 */
export function parsePermissions(
  payload: components['schemas']['MyPermissions'] | Record<string, unknown> | undefined,
): ReadonlySet<string> {
  const out = new Set<string>();
  if (!payload || typeof payload !== 'object') {
    return out;
  }
  const record = payload as Record<string, unknown>;
  for (const field of ['permissions', 'allowed', 'capabilities', 'grants'] as const) {
    if (record[field] !== undefined) {
      collectPermissionsFromValue(record[field], out);
    }
  }
  return out;
}

/**
 * Guards against open redirects in `/login?redirect=...`.
 * Allows only relative in-app paths starting with a single `/`.
 */
export function sanitizeRedirectPath(raw: unknown): string | undefined {
  if (typeof raw !== 'string') {
    return undefined;
  }
  const trimmed = raw.trim();
  if (!trimmed.startsWith('/')) {
    return undefined;
  }
  if (trimmed.startsWith('//') || trimmed.startsWith('/\\')) {
    return undefined;
  }
  if (trimmed.includes('://') || /[\r\n]/.test(trimmed)) {
    return undefined;
  }
  if (trimmed === '/login' || trimmed.startsWith('/login?') || trimmed.startsWith('/login#')) {
    return undefined;
  }
  return trimmed;
}

export interface AuthController {
  getSnapshot(): AuthState;
  subscribe(listener: () => void): () => void;
  isAuthenticated(): boolean;
  hasPermission(obj: string, act: string): boolean;
  hasAnyPermission(checks: readonly PermissionCheck[]): boolean;
  hasAllPermissions(checks: readonly PermissionCheck[]): boolean;
  ensureLoaded(): Promise<AuthState>;
  refreshAuth(): Promise<AuthState>;
  setAuthenticated(
    user: AuthUser,
    permissions: readonly PermissionCheck[] | ReadonlySet<string> | readonly string[],
    tokens?: SessionTokens,
  ): void;
  clearAuth(): void;
  logout(): Promise<void>;
}

export interface CreateAuthControllerOptions {
  apiClient?: ApiClient;
  tokenStore?: SessionTokenStore;
  initialState?: Partial<AuthState>;
  isOnline?: () => boolean;
}

const DEFAULT_LOADING_STATE: AuthState = {
  status: 'loading',
  user: null,
  permissions: new Set<string>(),
  permissionsLoaded: false,
};

function defaultIsOnline(): boolean {
  return typeof navigator === 'undefined' ? true : navigator.onLine;
}

export function createAuthController(
  options: CreateAuthControllerOptions = {},
): AuthController {
  const initialStatus: AuthStatus =
    options.initialState?.status ?? (options.apiClient ? 'loading' : 'unauthenticated');

  let state: AuthState = {
    ...DEFAULT_LOADING_STATE,
    ...options.initialState,
    status: initialStatus,
    permissions: options.initialState?.permissions
      ? new Set(options.initialState.permissions)
      : new Set<string>(),
    permissionsLoaded:
      options.initialState?.permissionsLoaded ??
      (initialStatus === 'authenticated' && options.initialState?.permissions !== undefined),
  };

  const listeners = new Set<() => void>();
  let inFlightLoad: Promise<AuthState> | null = null;
  let generation = 0;
  const checkOnline = options.isOnline ?? defaultIsOnline;

  const setState = (next: AuthState) => {
    state = next;
    for (const listener of listeners) {
      listener();
    }
  };

  const refreshAuth = async (): Promise<AuthState> => {
    if (!options.apiClient) {
      return state;
    }
    if (inFlightLoad !== null) {
      return inFlightLoad;
    }

    const client = options.apiClient;
    const myGeneration = ++generation;
    const loadPromise = (async (): Promise<AuthState> => {
      if (state.status !== 'authenticated') {
        setState({
          ...state,
          status: 'loading',
          errorMessage: undefined,
        });
      }

      try {
        const meResult = await client.GET('/api/v1/me');
        if (myGeneration !== generation) {
          return state;
        }
        if (meResult.response.status === 401) {
          options.tokenStore?.setTokens(null);
          const unauth: AuthState = {
            status: 'unauthenticated',
            user: null,
            permissions: new Set<string>(),
            permissionsLoaded: false,
          };
          setState(unauth);
          return unauth;
        }
        if (meResult.response.status !== 200) {
          const errState: AuthState = {
            status: 'error',
            user: null,
            permissions: new Set<string>(),
            permissionsLoaded: false,
            errorMessage: `Unable to load session (HTTP ${meResult.response.status}).`,
          };
          setState(errState);
          return errState;
        }

        const user = parseAuthUser(meResult.data);
        if (!user) {
          const errState: AuthState = {
            status: 'error',
            user: null,
            permissions: new Set<string>(),
            permissionsLoaded: false,
            errorMessage: 'Session response was missing user identity.',
          };
          setState(errState);
          return errState;
        }

        const permResult = await client.GET('/api/v1/me/permissions');
        if (myGeneration !== generation) {
          return state;
        }
        if (permResult.response.status === 401) {
          options.tokenStore?.setTokens(null);
          const unauth: AuthState = {
            status: 'unauthenticated',
            user: null,
            permissions: new Set<string>(),
            permissionsLoaded: false,
          };
          setState(unauth);
          return unauth;
        }
        if (permResult.response.status !== 200) {
          const errState: AuthState = {
            status: 'error',
            user,
            permissions: new Set<string>(),
            permissionsLoaded: false,
            errorMessage: `Unable to load permissions (HTTP ${permResult.response.status}).`,
          };
          setState(errState);
          return errState;
        }

        const permissions = parsePermissions(permResult.data);
        const authed: AuthState = {
          status: 'authenticated',
          user,
          permissions,
          permissionsLoaded: true,
        };
        setState(authed);
        return authed;
      } catch {
        if (myGeneration !== generation) {
          return state;
        }
        const offline = !checkOnline();
        const next: AuthState = {
          status: offline ? 'offline' : 'error',
          user: state.user,
          permissions: state.permissions,
          permissionsLoaded: state.permissionsLoaded,
          errorMessage: offline
            ? 'Offline — unable to reach HUGO.'
            : 'Unable to reach HUGO to verify your session.',
        };
        setState(next);
        return next;
      } finally {
        if (myGeneration === generation) {
          inFlightLoad = null;
        }
      }
    })();

    inFlightLoad = loadPromise;
    return loadPromise;
  };

  const ensureLoaded = async (): Promise<AuthState> => {
    if (state.status === 'loading') {
      return refreshAuth();
    }
    return state;
  };

  const clearAuth = () => {
    generation += 1;
    inFlightLoad = null;
    options.tokenStore?.setTokens(null);
    setState({
      status: 'unauthenticated',
      user: null,
      permissions: new Set<string>(),
      permissionsLoaded: false,
    });
  };

  const setAuthenticated = (
    user: AuthUser,
    permissions: readonly PermissionCheck[] | ReadonlySet<string> | readonly string[],
    tokens?: SessionTokens,
  ) => {
    generation += 1;
    inFlightLoad = null;
    if (tokens) {
      options.tokenStore?.setTokens(tokens);
    }
    setState({
      status: 'authenticated',
      user,
      permissions: toPermissionSet(permissions),
      permissionsLoaded: true,
    });
  };

  const logout = async (): Promise<void> => {
    try {
      if (options.apiClient) {
        await options.apiClient.POST('/api/v1/auth/logout', {
          params: {
            header: {
              'Idempotency-Key': createIdempotencyKey('logout'),
            },
          },
          body: {},
        });
      }
    } catch {
      // Always clear local session state even when the logout request fails.
    } finally {
      clearAuth();
    }
  };

  const hasPermission = (obj: string, act: string): boolean =>
    state.status === 'authenticated' && state.permissions.has(permissionKey(obj, act));

  return {
    getSnapshot: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    isAuthenticated: () => state.status === 'authenticated',
    hasPermission,
    hasAnyPermission: (checks) =>
      checks.length === 0
        ? state.status === 'authenticated'
        : checks.some((check) => hasPermission(check.obj, check.act)),
    hasAllPermissions: (checks) =>
      state.status === 'authenticated' &&
      checks.every((check) => hasPermission(check.obj, check.act)),
    ensureLoaded,
    refreshAuth,
    setAuthenticated,
    clearAuth,
    logout,
  };
}

const AuthControllerContext = createContext<AuthController | null>(null);

export interface AuthProviderProps {
  controller?: AuthController;
  initialState?: Partial<AuthState>;
  /** When true (default), automatically fetches `/api/v1/me` if starting in `loading`. */
  autoLoad?: boolean;
  children: ReactNode;
}

export function AuthProvider({
  controller: externalController,
  initialState,
  autoLoad = true,
  children,
}: AuthProviderProps) {
  const apiClient = useApiClient();
  const tokenStore = useSessionTokenStore();

  const internalController = useMemo(
    () =>
      externalController
        ? null
        : createAuthController({
            apiClient,
            tokenStore,
            initialState,
          }),
    [externalController, apiClient, tokenStore, initialState],
  );

  const controller = externalController ?? internalController!;

  useEffect(() => {
    if (autoLoad && controller.getSnapshot().status === 'loading') {
      void controller.ensureLoaded();
    }
  }, [autoLoad, controller]);

  return (
    <AuthControllerContext.Provider value={controller}>
      {children}
    </AuthControllerContext.Provider>
  );
}

export function useAuthController(): AuthController {
  const controller = useContext(AuthControllerContext);
  if (!controller) {
    throw new Error('useAuthController must be used inside AuthProvider');
  }
  return controller;
}

export interface AuthHookValue extends AuthState {
  readonly isAuthenticated: boolean;
  readonly hasPermission: (obj: string, act: string) => boolean;
  readonly hasAnyPermission: (checks: readonly PermissionCheck[]) => boolean;
  readonly hasAllPermissions: (checks: readonly PermissionCheck[]) => boolean;
  readonly refreshAuth: () => Promise<AuthState>;
  readonly setAuthenticated: AuthController['setAuthenticated'];
  readonly clearAuth: () => void;
  readonly logout: () => Promise<void>;
}

export function useAuth(): AuthHookValue {
  const controller = useAuthController();
  const snapshot = useSyncExternalStore(
    controller.subscribe,
    controller.getSnapshot,
    controller.getSnapshot,
  );

  return useMemo(
    () => ({
      ...snapshot,
      isAuthenticated: snapshot.status === 'authenticated',
      hasPermission: controller.hasPermission,
      hasAnyPermission: controller.hasAnyPermission,
      hasAllPermissions: controller.hasAllPermissions,
      refreshAuth: controller.refreshAuth,
      setAuthenticated: controller.setAuthenticated,
      clearAuth: controller.clearAuth,
      logout: controller.logout,
    }),
    [snapshot, controller],
  );
}

export function usePermissions() {
  const { permissions, permissionsLoaded, hasPermission, hasAnyPermission, hasAllPermissions } =
    useAuth();
  return {
    permissions,
    permissionsLoaded,
    hasPermission,
    hasAnyPermission,
    hasAllPermissions,
  };
}

export interface PermissionGateProps {
  /** Single required capability or any-of capability list from `getMyPermissions`. */
  require: PermissionCheck | readonly PermissionCheck[];
  /** When `all`, every check must be allowed; defaults to `any`. */
  match?: 'any' | 'all';
  /** `hide` omits children when unauthorized; `disable` wraps in an inert disabled container. */
  mode?: 'hide' | 'disable';
  fallback?: ReactNode;
  children: ReactNode;
}

export function PermissionGate({
  require,
  match = 'any',
  mode = 'hide',
  fallback = null,
  children,
}: PermissionGateProps) {
  const { hasAnyPermission, hasAllPermissions } = usePermissions();
  const checks = Array.isArray(require) ? require : [require];
  const allowed =
    match === 'all' ? hasAllPermissions(checks) : hasAnyPermission(checks);

  if (allowed) {
    return <>{children}</>;
  }

  switch (mode) {
    case 'hide':
      return <>{fallback}</>;
    case 'disable':
      return (
        <fieldset
          disabled
          aria-disabled="true"
          data-permission-denied="true"
          className="m-0 inline-flex border-0 p-0 opacity-50"
          onClickCapture={(event) => {
            event.preventDefault();
            event.stopPropagation();
          }}
        >
          {children}
        </fieldset>
      );
    default: {
      const _exhaustive: never = mode;
      return _exhaustive;
    }
  }
}

function subscribeOnlineStatus(callback: () => void): () => void {
  if (typeof window === 'undefined') {
    return () => {};
  }
  window.addEventListener('online', callback);
  window.addEventListener('offline', callback);
  return () => {
    window.removeEventListener('online', callback);
    window.removeEventListener('offline', callback);
  };
}

function getOnlineSnapshot(): boolean {
  return typeof navigator === 'undefined' ? true : navigator.onLine;
}

export function useOnlineStatus(): boolean {
  return useSyncExternalStore(subscribeOnlineStatus, getOnlineSnapshot, () => true);
}
