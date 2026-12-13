import { useCallback, useEffect, useRef, useState } from 'react';
import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from '../core/buildinfo.ts';
import {
  createDefaultOriginPermissionManager,
  type OriginPermissionManager,
} from '../core/permissions.ts';
import { DEFAULT_CLOUD_BASE_URL } from '../core/storage.ts';
import { evaluateSiteBlocklist } from '../send/blocklist.ts';
import {
  hasCapability,
  type ExtensionApiClient,
  type MyPermissions,
} from '../send/client.ts';

/**
 * Loads effective Casbin permissions for `ExtensionTabConsentPage`.
 * Only HTTP 403 maps to `null` (fail-closed missing permission); connectivity,
 * unpaired, 401, and 5xx errors throw so the page renders `ext-consent-error`
 * with `ext-consent-retry` instead of misreporting them as missing permission.
 * Local `hugod` native HTTP 501 is already synthesized into local-owner
 * capabilities by `ExtensionApiClient.getMyPermissions()`.
 */
export async function loadConsentPermissions(
  api: Pick<ExtensionApiClient, 'getMyPermissions'>,
): Promise<MyPermissions | null> {
  const res = await api.getMyPermissions();
  if (res.ok) {
    return res.data;
  }
  if (res.status === 403) {
    return null;
  }
  throw new Error(res.message);
}
import {
  type TabConsentGrant,
  type TabConsentManager,
} from './consent-store.ts';
import {
  ConsoleTabLogger,
  createTabLogEvent,
  type ExtTabLogger,
} from './logging.ts';

export interface PendingTabConsentRequest {
  readonly url: string;
  readonly tabId: number;
  readonly tabTitle?: string;
  readonly botId: string;
  readonly botName: string;
  readonly sessionId: string;
  readonly accountId?: string;
}

export interface TabConsentPageProps {
  readonly consent: TabConsentManager;
  readonly pendingRequest?: PendingTabConsentRequest;
  readonly permissionsManager?: OriginPermissionManager;
  readonly loadPermissions?: () => Promise<MyPermissions | null>;
  readonly isOnline?: () => boolean;
  readonly extraBlockedDomains?: readonly string[];
  readonly logger?: ExtTabLogger;
  readonly buildInfo?: ExtensionBuildInfo;
  readonly healthBaseUrl?: string;
  readonly onOpenUrl?: (url: string) => void;
  readonly onConsentResolved?: (outcome: 'allowed' | 'denied') => void;
}

type ConsentViewState =
  | { readonly kind: 'loading' }
  | { readonly kind: 'empty' }
  | { readonly kind: 'ready' }
  | { readonly kind: 'offline'; readonly message: string }
  | { readonly kind: 'error'; readonly message: string };

function defaultIsOnline(): boolean {
  return typeof navigator === 'undefined' ? true : navigator.onLine;
}

const EMPTY_DOMAINS: readonly string[] = [];

function defaultOpenUrl(url: string): void {
  if (typeof chrome !== 'undefined' && chrome.tabs?.create) {
    void chrome.tabs.create({ url });
    return;
  }
  if (typeof window !== 'undefined' && typeof window.open === 'function') {
    window.open(url, '_blank', 'noopener,noreferrer');
  }
}

/**
 * Per-site, per-session consent and instant revocation UI for "Work in my tab"
 * (`EXT-TAB`). Renders all 5 UI states (`loading`, `empty`, `error`, `ready`,
 * `offline`), explicit text status labels, Casbin `getMyPermissions` gating,
 * non-overridable site blocklist refusals, and the stamped `ui-version` footer.
 */
export function ExtensionTabConsentPage({
  consent,
  pendingRequest,
  permissionsManager: permsManagerProp,
  loadPermissions,
  isOnline = defaultIsOnline,
  extraBlockedDomains = EMPTY_DOMAINS,
  logger: loggerProp,
  buildInfo = EXTENSION_BUILD_INFO,
  healthBaseUrl = DEFAULT_CLOUD_BASE_URL,
  onOpenUrl = defaultOpenUrl,
  onConsentResolved,
}: TabConsentPageProps) {
  const [permissionsManager] = useState<OriginPermissionManager>(
    () => permsManagerProp ?? createDefaultOriginPermissionManager(),
  );
  const [logger] = useState<ExtTabLogger>(
    () => loggerProp ?? new ConsoleTabLogger(),
  );
  const isOnlineRef = useRef(isOnline);
  isOnlineRef.current = isOnline;
  const loadPermissionsRef = useRef(loadPermissions);
  loadPermissionsRef.current = loadPermissions;
  const hasPendingRef = useRef(Boolean(pendingRequest));
  hasPendingRef.current = Boolean(pendingRequest);

  const [view, setView] = useState<ConsentViewState>({ kind: 'loading' });
  const [grants, setGrants] = useState<readonly TabConsentGrant[]>([]);
  const [userPermissions, setUserPermissions] = useState<MyPermissions | null>(
    null,
  );
  const [decisionStatus, setDecisionStatus] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const canControlBrowser = hasCapability(
    userPermissions,
    'computer',
    'control',
  );

  const pendingBlockDecision = pendingRequest
    ? evaluateSiteBlocklist(pendingRequest.url, extraBlockedDomains)
    : undefined;

  const refresh = useCallback(async () => {
    setView({ kind: 'loading' });
    setActionError(null);

    if (!isOnlineRef.current()) {
      setView({
        kind: 'offline',
        message: 'Browser is offline. Reconnect to verify tab control policy.',
      });
      return;
    }

    try {
      if (loadPermissionsRef.current) {
        const perms = await loadPermissionsRef.current();
        setUserPermissions(perms);
      } else {
        setUserPermissions(null);
      }
      const active = await consent.listActiveGrants();
      setGrants(active);
      if (!hasPendingRef.current && active.length === 0) {
        setView({ kind: 'empty' });
      } else {
        setView({ kind: 'ready' });
      }
    } catch (err) {
      setView({
        kind: 'error',
        message:
          err instanceof Error
            ? err.message
            : 'Unable to load tab consent grants.',
      });
    }
  }, [consent]);

  useEffect(() => {
    void refresh();
    const unsub = consent.subscribe((all) => {
      const nowMs = Date.now();
      const active = all.filter((g) => {
        if (!g.active || g.revokedAt) return false;
        if (g.expiresAt) {
          const parsed = Date.parse(g.expiresAt);
          if (Number.isFinite(parsed) && parsed <= nowMs) {
            return false;
          }
        }
        return true;
      });
      setGrants(active);
      if (!hasPendingRef.current && active.length === 0) {
        setView((prev) => (prev.kind === 'ready' ? { kind: 'empty' } : prev));
      } else if (active.length > 0) {
        setView((prev) => (prev.kind === 'empty' ? { kind: 'ready' } : prev));
      }
    });
    return unsub;
  }, [consent, refresh]);

  const handleAllow = async () => {
    if (!pendingRequest || !canControlBrowser || busy) {
      return;
    }
    setBusy(true);
    setActionError(null);
    setDecisionStatus(null);
    try {
      if (pendingBlockDecision?.blocked) {
        setActionError(
          pendingBlockDecision.reason ??
            'Blocked by non-overridable site policy.',
        );
        return;
      }

      const originGranted = await permissionsManager.requestOriginPermission(
        pendingRequest.url,
      );
      if (!originGranted) {
        setActionError(
          `Host permission for ${pendingBlockDecision?.origin ?? pendingRequest.url} was denied.`,
        );
        logger.emit(
          createTabLogEvent(
            {
              action: 'consent_allow',
              outcome: 'permission_denied',
              account_id: pendingRequest.accountId,
              bot_id: pendingRequest.botId,
              error_code: 'host_permission_denied',
            },
            buildInfo,
          ),
        );
        return;
      }

      const res = await consent.grantConsent({
        url: pendingRequest.url,
        tabId: pendingRequest.tabId,
        botId: pendingRequest.botId,
        botName: pendingRequest.botName,
        sessionId: pendingRequest.sessionId,
        accountId: pendingRequest.accountId,
        extraBlockedDomains,
      });
      if (!res.ok) {
        setActionError(res.reason);
        return;
      }

      const active = await consent.listActiveGrants();
      setGrants(active);
      setDecisionStatus(
        `Active control granted to ${res.grant.botName} for ${res.grant.origin} (this session only).`,
      );
      onConsentResolved?.('allowed');
    } finally {
      setBusy(false);
    }
  };

  const handleDeny = () => {
    if (!pendingRequest) return;
    setActionError(null);
    setDecisionStatus(
      `Consent denied for ${pendingRequest.botName}. No actions will run in this tab.`,
    );
    logger.emit(
      createTabLogEvent(
        {
          action: 'consent_deny',
          outcome: 'consent_denied',
          account_id: pendingRequest.accountId,
          bot_id: pendingRequest.botId,
        },
        buildInfo,
      ),
    );
    onConsentResolved?.('denied');
  };

  const handleRevokeOne = async (grantId: string) => {
    setBusy(true);
    try {
      await consent.revokeGrant(grantId);
      const active = await consent.listActiveGrants();
      setGrants(active);
      setDecisionStatus('Tab control revoked. All actions stopped.');
      if (!pendingRequest && active.length === 0) {
        setView({ kind: 'empty' });
      }
    } finally {
      setBusy(false);
    }
  };

  const handleRevokeAll = async () => {
    setBusy(true);
    try {
      await consent.revokeAll();
      setGrants([]);
      setDecisionStatus('All active tab consents revoked.');
      if (!pendingRequest) {
        setView({ kind: 'empty' });
      }
    } finally {
      setBusy(false);
    }
  };

  const statusLabel = (() => {
    switch (view.kind) {
      case 'loading':
        return 'Loading consent state';
      case 'empty':
        return 'No active tab control';
      case 'offline':
        return 'Offline';
      case 'error':
        return 'Error';
      case 'ready':
        if (pendingBlockDecision?.blocked) return 'Blocked by site policy';
        if (grants.length > 0) return `Active control (${grants.length})`;
        return 'Consent required';
      default: {
        const exhaustive: never = view;
        return exhaustive;
      }
    }
  })();

  return (
    <div
      data-testid="ext-consent-root"
      style={{
        display: 'flex',
        flexDirection: 'column',
        minHeight: '100vh',
        backgroundColor: 'var(--hugo-surface-canvas, #0a1628)',
        color: 'var(--hugo-ink-primary, #f1f5f9)',
        fontFamily: 'var(--hugo-type-font-sans, system-ui, sans-serif)',
        padding: '16px',
        gap: '14px',
      }}
    >
      <header
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '8px',
        }}
      >
        <h1 style={{ margin: 0, fontSize: '18px' }}>Work in my tab — Consent</h1>
        <span
          data-testid="ext-consent-status"
          style={{
            padding: '2px 10px',
            borderRadius: '999px',
            fontSize: '12px',
            fontWeight: 600,
            border: '1px solid var(--hugo-fill-border, #2a3650)',
            backgroundColor: 'var(--hugo-fill-subtle, #161f33)',
          }}
        >
          {statusLabel}
        </span>
      </header>

      <main style={{ flex: 1, display: 'flex', flexDirection: 'column', gap: '12px' }}>
        {view.kind === 'loading' && (
          <section data-testid="ext-consent-loading" role="status">
            Loading per-site tab consent state…
          </section>
        )}

        {view.kind === 'empty' && (
          <section data-testid="ext-consent-empty">
            <p style={{ margin: 0 }}>
              No bots currently have consent to control any of your browser tabs.
            </p>
          </section>
        )}

        {view.kind === 'offline' && (
          <section data-testid="ext-consent-offline" role="status">
            <p style={{ margin: '0 0 8px' }}>{view.message}</p>
            <button
              type="button"
              data-testid="ext-consent-retry"
              onClick={() => {
                void refresh();
              }}
            >
              Retry
            </button>
          </section>
        )}

        {view.kind === 'error' && (
          <section data-testid="ext-consent-error" role="alert">
            <p style={{ margin: '0 0 8px' }}>{view.message}</p>
            <button
              type="button"
              data-testid="ext-consent-retry"
              onClick={() => {
                void refresh();
              }}
            >
              Retry
            </button>
          </section>
        )}

        {view.kind === 'ready' && (
          <section
            data-testid="ext-consent-ready"
            style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}
          >
            {pendingRequest && (
              <div
                data-testid="ext-consent-request-card"
                style={{
                  padding: '14px',
                  borderRadius: 'var(--hugo-radius-md, 8px)',
                  border: '1px solid var(--hugo-fill-border-strong, #3b4b6b)',
                  backgroundColor: 'var(--hugo-surface-card, #111c32)',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: '10px',
                }}
              >
                <div>
                  <strong>{pendingRequest.botName}</strong> asks to work in your
                  signed-in tab for{' '}
                  <code>
                    {pendingBlockDecision?.origin ?? pendingRequest.url}
                  </code>
                  .
                </div>
                <p
                  style={{
                    margin: 0,
                    fontSize: '13px',
                    color: 'var(--hugo-ink-secondary, #b0bacd)',
                  }}
                >
                  Scope: this site and attended session only. A visible banner
                  stays at the top of the tab while the bot is active, and you
                  can revoke access immediately at any time. Page text is always
                  treated as untrusted data.
                </p>

                {!canControlBrowser && (
                  <div
                    data-testid="ext-consent-permission-notice"
                    role="status"
                    style={{
                      color: 'var(--hugo-status-warn, #f5b841)',
                      fontSize: '12px',
                    }}
                  >
                    Permission required: your account does not have browser
                    control permission (`computer:control`).
                  </div>
                )}

                {pendingBlockDecision?.blocked ? (
                  <div
                    data-testid="ext-consent-blocked"
                    role="alert"
                    style={{
                      padding: '8px 10px',
                      borderRadius: 'var(--hugo-radius-sm, 6px)',
                      border: '1px solid var(--hugo-status-error, #f87171)',
                      backgroundColor: 'var(--hugo-status-error-surface, #3a191c)',
                      color: 'var(--hugo-status-error, #f87171)',
                      fontSize: '13px',
                    }}
                  >
                    {pendingBlockDecision.reason}
                  </div>
                ) : (
                  <div style={{ display: 'flex', gap: '8px' }}>
                    <button
                      type="button"
                      data-testid="ext-consent-allow"
                      disabled={!canControlBrowser || busy}
                      onClick={() => {
                        void handleAllow();
                      }}
                    >
                      Allow for this session
                    </button>
                    <button
                      type="button"
                      data-testid="ext-consent-deny"
                      disabled={busy}
                      onClick={handleDeny}
                    >
                      Deny
                    </button>
                  </div>
                )}
              </div>
            )}

            {decisionStatus && (
              <div data-testid="ext-consent-outcome" role="status">
                {decisionStatus}
              </div>
            )}

            {actionError && (
              <div data-testid="ext-consent-action-error" role="alert">
                {actionError}
              </div>
            )}

            {grants.length > 0 && (
              <div
                data-testid="ext-consent-grants"
                style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}
              >
                <div
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                  }}
                >
                  <strong>Active tab consents ({grants.length})</strong>
                  <button
                    type="button"
                    data-testid="ext-consent-revoke-all"
                    disabled={busy}
                    onClick={() => {
                      void handleRevokeAll();
                    }}
                  >
                    Stop all tabs
                  </button>
                </div>

                {grants.map((grant) => (
                  <div
                    key={grant.id}
                    data-testid="ext-consent-grant-row"
                    data-grant-id={grant.id}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: '8px',
                      padding: '10px',
                      borderRadius: 'var(--hugo-radius-sm, 6px)',
                      border: '1px solid var(--hugo-fill-border, #2a3650)',
                      backgroundColor: 'var(--hugo-fill-subtle, #161f33)',
                    }}
                  >
                    <div>
                      <div>
                        <strong>{grant.botName}</strong> · <code>{grant.origin}</code>
                      </div>
                      <div
                        style={{
                          fontSize: '12px',
                          color: 'var(--hugo-ink-secondary, #b0bacd)',
                        }}
                      >
                        Tab #{grant.tabId} · Session {grant.sessionId} · Active control
                      </div>
                    </div>
                    <button
                      type="button"
                      data-testid="ext-consent-revoke"
                      disabled={busy}
                      onClick={() => {
                        void handleRevokeOne(grant.id);
                      }}
                    >
                      Revoke
                    </button>
                  </div>
                ))}
              </div>
            )}
          </section>
        )}
      </main>

      <footer
        data-testid="ext-version-footer"
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'center',
          fontSize: '11px',
          color: 'var(--hugo-ink-muted, #949db2)',
          borderTop: '1px solid var(--hugo-fill-border, #2a3650)',
          paddingTop: '8px',
        }}
      >
        <span>HuGo Extension</span>
        <button
          type="button"
          data-testid="ui-version"
          onClick={() => onOpenUrl(`${healthBaseUrl}/health`)}
          style={{
            background: 'transparent',
            border: 0,
            color: 'inherit',
            cursor: 'pointer',
            textDecoration: 'underline',
            padding: 0,
            fontFamily: 'var(--hugo-type-font-mono, monospace)',
            fontSize: '11px',
          }}
        >
          v{buildInfo.version}
        </button>
      </footer>
    </div>
  );
}
