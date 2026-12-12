import { useCallback, useEffect, useState } from 'react';
import {
  type BackgroundEventTarget,
  type StorageChangedListener,
} from './background.ts';
import { EXTENSION_BUILD_INFO, type ExtensionBuildInfo } from './buildinfo.ts';
import {
  type Bot,
  type ConnectionState,
  type ExtensionConnection,
} from './connection.ts';
import {
  type ActivePairingSession,
  type ExtensionPairingClient,
} from './pair.ts';
import { type OriginPermissionManager } from './permissions.ts';
import { DEFAULT_CLOUD_BASE_URL, STORAGE_KEYS } from './storage.ts';

type PopupViewState =
  | { readonly kind: 'loading' }
  | {
      readonly kind: 'ready';
      readonly connection: Extract<ConnectionState, { mode: 'native' | 'cloud' }>;
      readonly bots: readonly Bot[];
    }
  | {
      readonly kind: 'empty';
      readonly connection: Extract<ConnectionState, { mode: 'native' | 'cloud' }>;
    }
  | {
      readonly kind: 'unpaired';
      readonly connection: Extract<ConnectionState, { mode: 'unpaired' }>;
    }
  | {
      readonly kind: 'offline';
      readonly connection: ConnectionState;
      readonly message: string;
    }
  | {
      readonly kind: 'error';
      readonly connection?: ConnectionState;
      readonly permissionRequired?: boolean;
      readonly message: string;
    };

export interface ExtensionRuntimeMessaging {
  sendMessage(message: unknown): Promise<unknown> | void;
}

export interface ExtensionPopupProps {
  readonly connection: ExtensionConnection;
  readonly pairing: ExtensionPairingClient;
  readonly permissions?: OriginPermissionManager;
  readonly buildInfo?: ExtensionBuildInfo;
  readonly onOpenUrl?: (url: string) => void;
  readonly autoPoll?: boolean;
  readonly storageEvents?: BackgroundEventTarget<StorageChangedListener>;
  readonly runtimeMessaging?: ExtensionRuntimeMessaging;
}

const DEFAULT_CHROME_RUNTIME_MESSAGING: ExtensionRuntimeMessaging = {
  sendMessage(message: unknown) {
    return chrome.runtime.sendMessage(message);
  },
};

function defaultOpenUrl(url: string): void {
  if (typeof chrome !== 'undefined' && chrome.tabs?.create) {
    void chrome.tabs.create({ url });
    return;
  }
  if (typeof window !== 'undefined' && typeof window.open === 'function') {
    window.open(url, '_blank', 'noopener,noreferrer');
  }
}

function getConnectionStatusBadge(view: PopupViewState): {
  readonly label: string;
  readonly tone: 'ok' | 'info' | 'warn' | 'error' | 'idle';
} {
  switch (view.kind) {
    case 'loading':
      return { label: 'Connecting', tone: 'info' };
    case 'ready':
    case 'empty':
      return view.connection.mode === 'native'
        ? { label: view.connection.label, tone: 'ok' }
        : { label: view.connection.label, tone: 'info' };
    case 'unpaired':
      return { label: view.connection.label, tone: 'warn' };
    case 'offline':
      return { label: 'Offline', tone: 'idle' };
    case 'error':
      return { label: 'Error', tone: 'error' };
    default: {
      const exhaustive: never = view;
      return { label: String(exhaustive), tone: 'idle' };
    }
  }
}

function hasCloudPairing(view: PopupViewState): boolean {
  switch (view.kind) {
    case 'ready':
    case 'empty':
    case 'offline':
      return view.connection.mode === 'cloud';
    case 'error':
      return view.connection?.mode === 'cloud';
    case 'loading':
    case 'unpaired':
      return false;
    default: {
      const exhaustive: never = view;
      return Boolean(exhaustive);
    }
  }
}

function getCloudOrigin(view: PopupViewState, inputUrl: string): string {
  switch (view.kind) {
    case 'ready':
    case 'empty':
      return view.connection.mode === 'cloud'
        ? view.connection.cloudBaseUrl
        : inputUrl || DEFAULT_CLOUD_BASE_URL;
    case 'unpaired':
      return view.connection.cloudBaseUrl;
    case 'offline':
      return view.connection.mode === 'native'
        ? inputUrl || DEFAULT_CLOUD_BASE_URL
        : view.connection.cloudBaseUrl;
    case 'error':
      if (view.connection && view.connection.mode !== 'native') {
        return view.connection.cloudBaseUrl;
      }
      return inputUrl || DEFAULT_CLOUD_BASE_URL;
    case 'loading':
      return inputUrl || DEFAULT_CLOUD_BASE_URL;
    default: {
      const exhaustive: never = view;
      return String(exhaustive);
    }
  }
}

export function ExtensionPopup({
  connection,
  pairing,
  permissions,
  buildInfo = EXTENSION_BUILD_INFO,
  onOpenUrl = defaultOpenUrl,
  autoPoll = true,
  storageEvents,
  runtimeMessaging,
}: ExtensionPopupProps) {
  const resolvedPermissions = permissions ?? pairing.getPermissions();
  const resolvedStorageEvents:
    | BackgroundEventTarget<StorageChangedListener>
    | undefined =
    storageEvents ??
    (typeof chrome !== 'undefined' ? chrome.storage?.onChanged : undefined);
  const resolvedRuntimeMessaging: ExtensionRuntimeMessaging | undefined =
    runtimeMessaging ??
    (typeof chrome !== 'undefined' &&
    typeof chrome.runtime?.sendMessage === 'function'
      ? DEFAULT_CHROME_RUNTIME_MESSAGING
      : undefined);
  const [view, setView] = useState<PopupViewState>({ kind: 'loading' });
  const [selectedBot, setSelectedBot] = useState<Bot | null>(null);
  const [cloudUrlInput, setCloudUrlInput] = useState<string>(DEFAULT_CLOUD_BASE_URL);
  const [pairingSession, setPairingSession] = useState<ActivePairingSession | null>(
    null,
  );
  const [pairingStatusText, setPairingStatusText] = useState<string>('');
  const [pairingBusy, setPairingBusy] = useState<boolean>(false);

  const applyPollOutcome = useCallback(
    async (
      session: ActivePairingSession,
      onLinked: () => Promise<void>,
    ): Promise<void> => {
      setPairingBusy(true);
      try {
        const outcome = await pairing.pollPairing(session);
        switch (outcome.kind) {
          case 'pending':
            setPairingStatusText('Waiting for approval on /link...');
            break;
          case 'linked':
            setPairingSession(null);
            setPairingStatusText('Paired with HuGo Cloud.');
            await onLinked();
            break;
          case 'expired':
            setPairingSession(null);
            setPairingStatusText(outcome.message);
            break;
          case 'refused':
            setPairingSession(null);
            setPairingStatusText(outcome.message);
            break;
          case 'offline':
            setPairingStatusText(outcome.message);
            break;
          case 'error':
            setPairingStatusText(outcome.message);
            break;
          default: {
            const exhaustive: never = outcome;
            setPairingStatusText(`Unexpected poll result: ${String(exhaustive)}`);
          }
        }
      } finally {
        setPairingBusy(false);
      }
    },
    [pairing],
  );

  const loadBots = useCallback(async () => {
    setView({ kind: 'loading' });
    setSelectedBot(null);
    try {
      const result = await connection.listBots();
      switch (result.kind) {
        case 'ok':
          setPairingSession(null);
          if (result.bots.length === 0) {
            setView({ kind: 'empty', connection: result.connection });
          } else {
            setView({
              kind: 'ready',
              connection: result.connection,
              bots: result.bots,
            });
          }
          break;
        case 'unpaired': {
          setCloudUrlInput(result.connection.cloudBaseUrl);
          setView({ kind: 'unpaired', connection: result.connection });
          const resumed = await pairing.resumePairing();
          if (resumed) {
            setCloudUrlInput(resumed.cloudBaseUrl);
            setPairingSession(resumed);
            if (resolvedRuntimeMessaging) {
              setPairingStatusText(
                'Resumed active pairing session. Waiting for approval on /link...',
              );
              try {
                void Promise.resolve(
                  resolvedRuntimeMessaging.sendMessage({
                    type: 'hugo.ext.pair_poll',
                  }),
                ).catch(() => undefined);
              } catch {
                // Background worker polls automatically on startup and storage changes.
              }
            } else {
              setPairingStatusText(
                'Resumed active pairing session. Checking approval status...',
              );
              await applyPollOutcome(resumed, loadBots);
            }
          }
          break;
        }
        case 'offline':
          setView({
            kind: 'offline',
            connection: result.connection,
            message: result.message,
          });
          break;
        case 'error':
          setView({
            kind: 'error',
            connection: result.connection,
            permissionRequired: result.permissionRequired,
            message: result.message,
          });
          break;
        default: {
          const exhaustive: never = result;
          setView({
            kind: 'error',
            message: `Unexpected connection result: ${String(exhaustive)}`,
          });
        }
      }
    } catch (err) {
      setView({
        kind: 'error',
        message:
          err instanceof Error ? err.message : 'Unable to reach HuGo bots.',
      });
    }
  }, [applyPollOutcome, connection, pairing, resolvedRuntimeMessaging]);

  useEffect(() => {
    void loadBots();
  }, [loadBots]);

  useEffect(() => {
    if (!resolvedStorageEvents) {
      return undefined;
    }
    const listener: StorageChangedListener = (changes, areaName) => {
      if (areaName === 'local' && STORAGE_KEYS.pairedDevice in changes) {
        const change = changes[STORAGE_KEYS.pairedDevice];
        if (change?.newValue) {
          setPairingSession(null);
          setPairingStatusText('Paired with HuGo Cloud.');
          void loadBots();
        } else if (change?.oldValue && !change?.newValue) {
          setPairingSession(null);
          void loadBots();
        }
      }
      if (
        (areaName === 'session' || areaName === 'local') &&
        STORAGE_KEYS.pendingPairing in changes
      ) {
        const change = changes[STORAGE_KEYS.pendingPairing];
        if (!change?.newValue) {
          setPairingSession((current) => {
            if (!current) {
              return current;
            }
            const oldRec = change?.oldValue as
              | { start?: { device_code?: string } }
              | undefined;
            if (
              !oldRec?.start?.device_code ||
              oldRec.start.device_code === current.start.device_code
            ) {
              return null;
            }
            return current;
          });
        }
      }
    };
    resolvedStorageEvents.addListener(listener);
    return () => {
      resolvedStorageEvents.removeListener?.(listener);
    };
  }, [loadBots, resolvedStorageEvents]);

  const handleStartPairing = useCallback(async () => {
    setPairingBusy(true);
    setPairingStatusText('Requesting host access and one-time pairing code...');
    try {
      const session = await pairing.startPairing({
        cloudBaseUrl: cloudUrlInput,
      });
      setCloudUrlInput(session.cloudBaseUrl);
      setPairingSession(session);
      setPairingStatusText(
        'Enter this code on /link in HuGo to approve this extension.',
      );
    } catch (err) {
      setPairingStatusText(
        err instanceof Error ? err.message : 'Failed to start pairing.',
      );
    } finally {
      setPairingBusy(false);
    }
  }, [cloudUrlInput, pairing]);

  const handlePollPairing = useCallback(async () => {
    if (!pairingSession) {
      return;
    }
    await applyPollOutcome(pairingSession, loadBots);
  }, [applyPollOutcome, loadBots, pairingSession]);

  const handleCancelPairing = useCallback(async () => {
    await pairing.cancelPairing();
    setPairingSession(null);
    setPairingStatusText('Pairing cancelled.');
  }, [pairing]);

  useEffect(() => {
    if (!autoPoll || !pairingSession) {
      return undefined;
    }
    // Delegate background polling to the single service-worker poller when the
    // extension runtime messaging channel is present so popup and background do
    // not race on the single-use device_code.
    if (resolvedRuntimeMessaging) {
      try {
        void Promise.resolve(
          resolvedRuntimeMessaging.sendMessage({ type: 'hugo.ext.pair_poll' }),
        ).catch(() => undefined);
      } catch {
        // Ignore transient wake errors; storage.onChanged reflects completion.
      }
      return undefined;
    }
    const intervalMs = Math.max(
      2000,
      (pairingSession.start.interval_seconds || 5) * 1000,
    );
    const timer = globalThis.setInterval(() => {
      void handlePollPairing();
    }, intervalMs);
    return () => {
      globalThis.clearInterval(timer);
    };
  }, [autoPoll, handlePollPairing, pairingSession, resolvedRuntimeMessaging]);

  const handleUnpair = useCallback(async () => {
    await pairing.unpair();
    setPairingSession(null);
    setPairingStatusText('');
    await loadBots();
  }, [loadBots, pairing]);

  const handleGrantHostPermission = useCallback(async () => {
    const origin = getCloudOrigin(view, cloudUrlInput);
    try {
      const granted = await resolvedPermissions.requestOriginPermission(origin);
      if (granted) {
        await loadBots();
      } else {
        setView({
          kind: 'error',
          connection: view.kind === 'loading' ? undefined : view.connection,
          permissionRequired: true,
          message: `Host permission for ${origin} was not granted. Grant access to connect to HuGo Cloud.`,
        });
      }
    } catch (err) {
      setView({
        kind: 'error',
        connection: view.kind === 'loading' ? undefined : view.connection,
        permissionRequired: true,
        message:
          err instanceof Error
            ? err.message
            : `Unable to request host permission for ${origin}.`,
      });
    }
  }, [cloudUrlInput, loadBots, resolvedPermissions, view]);

  const badge = getConnectionStatusBadge(view);
  const healthUrl = `${getCloudOrigin(view, cloudUrlInput).replace(/\/$/, '')}/health`;
  const showUnpair = hasCloudPairing(view);

  return (
    <div className="hugo-ext-root" data-theme="dark">
      <header className="hugo-ext-header">
        <div className="hugo-ext-brand">
          <span className="hugo-ext-title">HuGo</span>
          <span
            className={`hugo-ext-badge hugo-ext-badge--${badge.tone}`}
            data-testid="ext-connection-mode"
            role="status"
          >
            {badge.label}
          </span>
        </div>
        <div className="hugo-ext-actions">
          <button
            type="button"
            className="hugo-ext-btn hugo-ext-btn--ghost"
            data-testid="ext-refresh"
            onClick={() => {
              void loadBots();
            }}
          >
            Refresh
          </button>
          {showUnpair && (
            <button
              type="button"
              className="hugo-ext-btn hugo-ext-btn--ghost"
              data-testid="ext-unpair"
              onClick={() => {
                void handleUnpair();
              }}
            >
              Unpair
            </button>
          )}
        </div>
      </header>

      <main className="hugo-ext-main">
        {view.kind === 'loading' && (
          <section className="hugo-ext-state" data-testid="ext-state-loading">
            <p className="hugo-ext-state-title">Connecting to HuGo</p>
            <p className="hugo-ext-state-body">
              Checking local hugod native host and paired cloud session...
            </p>
          </section>
        )}

        {view.kind === 'ready' && (
          <section className="hugo-ext-roster" data-testid="ext-state-ready">
            <div className="hugo-ext-section-head">
              <h2 className="hugo-ext-section-title">Bots</h2>
              <span className="hugo-ext-count">{view.bots.length} available</span>
            </div>
            <ul className="hugo-ext-bot-list" aria-label="Bot roster">
              {view.bots.map((bot, idx) => {
                const botId = bot.id ?? `bot-${idx}`;
                const botName = bot.name ?? botId;
                const isSelected = selectedBot?.id === bot.id;
                return (
                  <li key={botId}>
                    <button
                      type="button"
                      className={`hugo-ext-bot-row${isSelected ? ' hugo-ext-bot-row--selected' : ''}`}
                      data-testid="roster-row"
                      data-bot-id={botId}
                      onClick={() => setSelectedBot(bot)}
                    >
                      <span className="hugo-ext-bot-name">{botName}</span>
                      <span className="hugo-ext-bot-meta">
                        <span className="hugo-ext-bot-id">{botId}</span>
                        <span className="hugo-ext-bot-status">Ready</span>
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
            {selectedBot && (
              <div className="hugo-ext-selected" data-testid="ext-selected-bot">
                <strong>{selectedBot.name ?? selectedBot.id}</strong>
                <span>
                  {view.connection.mode === 'native'
                    ? 'Active over local native messaging'
                    : 'Active over paired cloud session'}
                </span>
              </div>
            )}
          </section>
        )}

        {view.kind === 'empty' && (
          <section className="hugo-ext-state" data-testid="ext-state-empty">
            <p className="hugo-ext-state-title">No bots found</p>
            <p className="hugo-ext-state-body">
              Connected via {view.connection.label}, but no bots are configured yet.
            </p>
          </section>
        )}

        {view.kind === 'unpaired' && (
          <section className="hugo-ext-pairing" data-testid="ext-pairing-flow">
            <h2 className="hugo-ext-section-title">Pair this browser extension</h2>
            <p className="hugo-ext-state-body">
              Local hugod is not detected. Pair with HuGo Cloud using a one-time code
              through <code>/link</code> to access your bots.
            </p>

            <label className="hugo-ext-field" htmlFor="ext-cloud-url">
              <span>HuGo Cloud URL</span>
              <input
                id="ext-cloud-url"
                type="url"
                className="hugo-ext-input"
                data-testid="ext-cloud-url"
                value={cloudUrlInput}
                onChange={(event) => setCloudUrlInput(event.target.value)}
                placeholder={DEFAULT_CLOUD_BASE_URL}
              />
            </label>

            {!pairingSession ? (
              <button
                type="button"
                className="hugo-ext-btn hugo-ext-btn--primary"
                data-testid="ext-pair-start"
                disabled={pairingBusy}
                onClick={() => {
                  void handleStartPairing();
                }}
              >
                {pairingBusy ? 'Generating code...' : 'Get pairing code'}
              </button>
            ) : (
              <div className="hugo-ext-pair-card">
                <span className="hugo-ext-pair-label">One-time code</span>
                <code className="hugo-ext-pair-code" data-testid="ext-pair-code">
                  {pairingSession.start.user_code}
                </code>
                <div className="hugo-ext-pair-actions">
                  <button
                    type="button"
                    className="hugo-ext-btn hugo-ext-btn--primary"
                    data-testid="ext-pair-open-link"
                    onClick={() => onOpenUrl(pairingSession.verificationUrl)}
                  >
                    Open /link to approve
                  </button>
                  <button
                    type="button"
                    className="hugo-ext-btn hugo-ext-btn--ghost"
                    data-testid="ext-pair-poll"
                    disabled={pairingBusy}
                    onClick={() => {
                      void handlePollPairing();
                    }}
                  >
                    {pairingBusy ? 'Checking...' : 'Check status'}
                  </button>
                  <button
                    type="button"
                    className="hugo-ext-btn hugo-ext-btn--ghost"
                    data-testid="ext-pair-cancel"
                    disabled={pairingBusy}
                    onClick={() => {
                      void handleCancelPairing();
                    }}
                  >
                    Cancel
                  </button>
                </div>
              </div>
            )}

            {pairingStatusText && (
              <p className="hugo-ext-status-note" role="status">
                {pairingStatusText}
              </p>
            )}
          </section>
        )}

        {view.kind === 'offline' && (
          <section className="hugo-ext-state" data-testid="ext-state-offline">
            <p className="hugo-ext-state-title">Offline</p>
            <p className="hugo-ext-state-body">{view.message}</p>
          </section>
        )}

        {view.kind === 'error' && (
          <section className="hugo-ext-state" data-testid="ext-state-error">
            <p className="hugo-ext-state-title">Connection error</p>
            <p className="hugo-ext-state-body">{view.message}</p>
            {view.permissionRequired && (
              <button
                type="button"
                className="hugo-ext-btn hugo-ext-btn--primary"
                data-testid="ext-grant-permission"
                onClick={() => {
                  void handleGrantHostPermission();
                }}
              >
                Grant host access
              </button>
            )}
          </section>
        )}
      </main>

      <footer className="hugo-ext-footer">
        <button
          type="button"
          className="hugo-ext-version-link"
          data-testid="ui-version"
          onClick={() => onOpenUrl(healthUrl)}
        >
          v{buildInfo.version}
        </button>
      </footer>
    </div>
  );
}
