import type { ExtensionConnection } from './connection.ts';
import type { ExtensionPairingClient } from './pair.ts';
import { STORAGE_KEYS } from './storage.ts';

export interface BadgeActionApi {
  setBadgeText(details: { text: string }): void | Promise<void>;
}

export interface StorageChangeMap {
  readonly [key: string]: {
    readonly oldValue?: unknown;
    readonly newValue?: unknown;
  };
}

export type StorageChangedListener = (
  changes: StorageChangeMap,
  areaName: string,
) => void;

export interface BackgroundEventTarget<T extends (...args: never[]) => unknown> {
  addListener(listener: T): void;
  removeListener?(listener: T): void;
}

export interface BackgroundChromeApi {
  readonly action?: BadgeActionApi;
  readonly runtime?: {
    readonly onStartup?: BackgroundEventTarget<() => void>;
    readonly onInstalled?: BackgroundEventTarget<() => void>;
    readonly onMessage?: BackgroundEventTarget<
      (
        message: unknown,
        sender: unknown,
        sendResponse: (response: unknown) => void,
      ) => boolean | void
    >;
  };
  readonly storage?: {
    readonly onChanged?: BackgroundEventTarget<StorageChangedListener>;
  };
}

export async function syncActionBadge(
  connection: ExtensionConnection,
  actionApi?: BadgeActionApi,
): Promise<'LOC' | 'CLD' | 'PAIR'> {
  const state = await connection.resolveConnection();
  let text: 'LOC' | 'CLD' | 'PAIR';
  switch (state.mode) {
    case 'native':
      text = 'LOC';
      break;
    case 'cloud':
      text = 'CLD';
      break;
    case 'unpaired':
      text = 'PAIR';
      break;
    default: {
      const exhaustive: never = state;
      throw new Error(`Unhandled connection mode: ${String(exhaustive)}`);
    }
  }
  const target =
    actionApi ??
    (typeof chrome !== 'undefined' ? chrome.action : undefined);
  if (target?.setBadgeText) {
    await target.setBadgeText({ text });
  }
  return text;
}

export interface BackgroundRuntimeHandle {
  readonly stop: () => void;
  readonly pollPendingNow: () => Promise<void>;
}

export function registerBackgroundRuntime(options: {
  readonly connection: ExtensionConnection;
  readonly pairing: ExtensionPairingClient;
  readonly chromeApi?: BackgroundChromeApi;
  readonly minPollIntervalMs?: number;
}): BackgroundRuntimeHandle {
  const { connection, pairing } = options;
  const chromeApi: BackgroundChromeApi | undefined =
    options.chromeApi ?? (typeof chrome !== 'undefined' ? chrome : undefined);
  const minPollIntervalMs = options.minPollIntervalMs ?? 2000;

  let disposed = false;
  let pollTimer: ReturnType<typeof globalThis.setTimeout> | undefined;
  let pollInFlight = false;
  let rescheduleNeeded = false;

  const clearPollTimer = (): void => {
    if (pollTimer !== undefined) {
      globalThis.clearTimeout(pollTimer);
      pollTimer = undefined;
    }
  };

  const pollPendingNow = async (): Promise<void> => {
    if (disposed) {
      return;
    }
    if (pollInFlight) {
      rescheduleNeeded = true;
      return;
    }
    pollInFlight = true;
    rescheduleNeeded = false;
    clearPollTimer();
    try {
      const session = await pairing.resumePairing();
      if (!session || disposed) {
        return;
      }
      const outcome = await pairing.pollPairing(session);
      switch (outcome.kind) {
        case 'pending': {
          if (!disposed && !rescheduleNeeded) {
            const delayMs = Math.max(
              minPollIntervalMs,
              (outcome.intervalSeconds || 5) * 1000,
            );
            pollTimer = globalThis.setTimeout(() => {
              void pollPendingNow();
            }, delayMs);
          }
          break;
        }
        case 'linked': {
          await syncActionBadge(connection, chromeApi?.action);
          break;
        }
        case 'offline': {
          if (!disposed && !rescheduleNeeded) {
            const delayMs = Math.max(
              minPollIntervalMs,
              (session.start.interval_seconds || 5) * 1000,
            );
            pollTimer = globalThis.setTimeout(() => {
              void pollPendingNow();
            }, delayMs);
          }
          break;
        }
        case 'expired':
        case 'refused':
        case 'error':
          break;
        default: {
          const exhaustive: never = outcome;
          throw new Error(`Unhandled pairing outcome: ${String(exhaustive)}`);
        }
      }
    } finally {
      pollInFlight = false;
      if (!disposed && rescheduleNeeded) {
        rescheduleNeeded = false;
        clearPollTimer();
        void pollPendingNow();
      }
    }
  };

  void syncActionBadge(connection, chromeApi?.action);
  void pollPendingNow();

  const onLifecycle = (): void => {
    void syncActionBadge(connection, chromeApi?.action);
    void pollPendingNow();
  };

  chromeApi?.runtime?.onStartup?.addListener(onLifecycle);
  chromeApi?.runtime?.onInstalled?.addListener(onLifecycle);

  const onStorageChanged: StorageChangedListener = (changes, areaName) => {
    if (
      areaName === 'local' &&
      (STORAGE_KEYS.pairedDevice in changes ||
        STORAGE_KEYS.cloudBaseUrl in changes)
    ) {
      void syncActionBadge(connection, chromeApi?.action);
    }

    if (
      (areaName === 'session' || areaName === 'local') &&
      STORAGE_KEYS.pendingPairing in changes
    ) {
      const change = changes[STORAGE_KEYS.pendingPairing];
      if (change?.newValue) {
        void pollPendingNow();
      } else {
        rescheduleNeeded = false;
        clearPollTimer();
      }
    }
  };

  chromeApi?.storage?.onChanged?.addListener(onStorageChanged);

  const onMessage = (
    message: unknown,
    _sender: unknown,
    sendResponse: (response: unknown) => void,
  ): boolean => {
    if (!message || typeof message !== 'object' || !('type' in message)) {
      return false;
    }
    const req = message as { type: string };
    if (req.type === 'hugo.ext.status') {
      void connection
        .resolveConnection()
        .then((state) => sendResponse({ ok: true, state }))
        .catch((err: unknown) =>
          sendResponse({
            ok: false,
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      return true;
    }
    if (req.type === 'hugo.ext.list_bots') {
      void connection
        .listBots()
        .then((result) => sendResponse({ ok: true, result }))
        .catch((err: unknown) =>
          sendResponse({
            ok: false,
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      return true;
    }
    if (req.type === 'hugo.ext.pair_poll') {
      void pollPendingNow()
        .then(() => sendResponse({ ok: true }))
        .catch((err: unknown) =>
          sendResponse({
            ok: false,
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      return true;
    }
    return false;
  };

  chromeApi?.runtime?.onMessage?.addListener(onMessage);

  return {
    pollPendingNow,
    stop: () => {
      disposed = true;
      clearPollTimer();
      chromeApi?.runtime?.onStartup?.removeListener?.(onLifecycle);
      chromeApi?.runtime?.onInstalled?.removeListener?.(onLifecycle);
      chromeApi?.storage?.onChanged?.removeListener?.(onStorageChanged);
      chromeApi?.runtime?.onMessage?.removeListener?.(onMessage);
    },
  };
}
