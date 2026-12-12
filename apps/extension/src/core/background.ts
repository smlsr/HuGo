import type { ExtensionConnection } from './connection.ts';
import type { ExtensionPairingClient, PairingPollOutcome } from './pair.ts';
import {
  STORAGE_KEYS,
  readRawPendingPairing,
  type LastPairingOutcomeRecord,
} from './storage.ts';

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

function badgeTextForState(
  state: Awaited<ReturnType<ExtensionConnection['resolveConnection']>>,
): 'LOC' | 'CLD' | 'PAIR' {
  switch (state.mode) {
    case 'native':
      return 'LOC';
    case 'cloud':
      return 'CLD';
    case 'unpaired':
      return 'PAIR';
    default: {
      const exhaustive: never = state;
      throw new Error(`Unhandled connection mode: ${String(exhaustive)}`);
    }
  }
}

export async function syncActionBadge(
  connection: ExtensionConnection,
  actionApi?: BadgeActionApi,
): Promise<'LOC' | 'CLD' | 'PAIR'> {
  const state = await connection.resolveConnection();
  const text = badgeTextForState(state);
  const target =
    actionApi ??
    (typeof chrome !== 'undefined' ? chrome.action : undefined);
  if (target?.setBadgeText) {
    await target.setBadgeText({ text });
  }
  return text;
}

export type PollPairingResult =
  | { readonly kind: 'idle' }
  | {
      readonly kind: 'outcome';
      readonly deviceCode: string;
      readonly outcome: PairingPollOutcome;
    };

export interface BackgroundRuntimeHandle {
  readonly stop: () => void;
  readonly pollPendingNow: () => Promise<PollPairingResult>;
}

function formatPairingOutcomeMessage(outcome: PairingPollOutcome): string {
  switch (outcome.kind) {
    case 'pending':
      return 'Waiting for approval on /link...';
    case 'linked':
      return 'Paired with HuGo Cloud.';
    case 'expired':
    case 'refused':
    case 'offline':
    case 'error':
      return outcome.message;
    default: {
      const exhaustive: never = outcome;
      return `Unexpected pairing outcome: ${String(exhaustive)}`;
    }
  }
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
  let inFlightPromise: Promise<PollPairingResult> | null = null;
  let inFlightDeviceCode: string | null = null;
  let latestControlEpoch = 0;
  let badgeSyncSeq = 0;
  let rescheduleNeeded = false;
  let pendingReplacementDeviceCode: string | null = null;

  const clearPollTimer = (): void => {
    if (pollTimer !== undefined) {
      globalThis.clearTimeout(pollTimer);
      pollTimer = undefined;
    }
  };

  const getCurrentControlEpoch = async (): Promise<number> => {
    const stored = await pairing.readControlEpoch();
    if (stored > latestControlEpoch) {
      latestControlEpoch = stored;
    }
    return latestControlEpoch;
  };

  const syncBadgeGuarded = async (expectedEpoch?: number): Promise<void> => {
    const seq = ++badgeSyncSeq;
    const state = await connection.resolveConnection();
    if (disposed || seq !== badgeSyncSeq) {
      return;
    }
    if (
      expectedEpoch !== undefined &&
      (await getCurrentControlEpoch()) !== expectedEpoch
    ) {
      return;
    }
    if (disposed || seq !== badgeSyncSeq) {
      return;
    }
    const target =
      chromeApi?.action ??
      (typeof chrome !== 'undefined' ? chrome.action : undefined);
    if (target?.setBadgeText) {
      await target.setBadgeText({ text: badgeTextForState(state) });
    }
  };

  const persistOutcomeIfEpochMatches = async (
    expectedEpoch: number,
    record: LastPairingOutcomeRecord,
  ): Promise<boolean> => {
    if (disposed || (await getCurrentControlEpoch()) !== expectedEpoch) {
      return false;
    }
    await pairing.writeLastPairingOutcome(record);
    if (disposed || (await getCurrentControlEpoch()) !== expectedEpoch) {
      const stored = await pairing.readLastPairingOutcome();
      if (
        stored &&
        stored.device_code === record.device_code &&
        stored.at === record.at
      ) {
        await pairing.clearLastPairingOutcome();
      }
      return false;
    }
    return true;
  };

  const pollPendingNow = (
    expectedDeviceCode?: string,
  ): Promise<PollPairingResult> => {
    if (disposed) {
      return Promise.resolve({ kind: 'idle' });
    }
    if (inFlightPromise) {
      return inFlightPromise;
    }
    inFlightDeviceCode = expectedDeviceCode ?? null;
    clearPollTimer();

    const runPoll = async (): Promise<PollPairingResult> => {
      try {
        const pollStartEpoch = await getCurrentControlEpoch();
        const inspected = await pairing.inspectPendingPairing();
        if (disposed) {
          return { kind: 'idle' };
        }
        switch (inspected.kind) {
          case 'none':
            return { kind: 'idle' };
          case 'expired': {
            const replacedByNewer =
              rescheduleNeeded &&
              pendingReplacementDeviceCode !== null &&
              pendingReplacementDeviceCode !== inspected.deviceCode;
            if (replacedByNewer) {
              return { kind: 'idle' };
            }
            const outcomeRecord: LastPairingOutcomeRecord = {
              device_code: inspected.deviceCode,
              status: 'expired',
              message: formatPairingOutcomeMessage(inspected.outcome),
              at: new Date(pairing.getNow()).toISOString(),
            };
            const wrote = await persistOutcomeIfEpochMatches(
              inspected.controlEpoch,
              outcomeRecord,
            );
            if (!wrote) {
              return { kind: 'idle' };
            }
            return {
              kind: 'outcome',
              deviceCode: inspected.deviceCode,
              outcome: inspected.outcome,
            };
          }
          case 'active':
            break;
          default: {
            const exhaustive: never = inspected;
            throw new Error(
              `Unhandled pending pairing inspection: ${String(exhaustive)}`,
            );
          }
        }

        const session = inspected.session;
        const sessionEpoch = session.controlEpoch ?? pollStartEpoch;
        inFlightDeviceCode = session.start.device_code;
        if (
          rescheduleNeeded &&
          pendingReplacementDeviceCode === session.start.device_code
        ) {
          rescheduleNeeded = false;
          pendingReplacementDeviceCode = null;
        }

        const outcome = await pairing.pollPairing(session);
        const replacedByNewer =
          rescheduleNeeded &&
          pendingReplacementDeviceCode !== null &&
          pendingReplacementDeviceCode !== session.start.device_code;

        if (
          disposed ||
          outcome.stale ||
          replacedByNewer ||
          (await getCurrentControlEpoch()) !== sessionEpoch
        ) {
          return { kind: 'idle' };
        }

        if (
          outcome.kind === 'pending' ||
          outcome.kind === 'offline' ||
          outcome.kind === 'error'
        ) {
          const currentPending = await readRawPendingPairing(
            pairing.getSessionStorage(),
          );
          if (
            currentPending?.start.device_code !== session.start.device_code ||
            (await getCurrentControlEpoch()) !== sessionEpoch
          ) {
            return { kind: 'idle' };
          }
        }

        const outcomeRecord: LastPairingOutcomeRecord = {
          device_code: session.start.device_code,
          status: outcome.kind,
          message: formatPairingOutcomeMessage(outcome),
          at: new Date(pairing.getNow()).toISOString(),
          ...(outcome.kind === 'pending'
            ? { interval_seconds: outcome.intervalSeconds }
            : {}),
        };
        const wrote = await persistOutcomeIfEpochMatches(
          sessionEpoch,
          outcomeRecord,
        );
        if (!wrote) {
          return { kind: 'idle' };
        }

        switch (outcome.kind) {
          case 'pending': {
            if (
              !disposed &&
              !rescheduleNeeded &&
              (await getCurrentControlEpoch()) === sessionEpoch
            ) {
              const delayMs = Math.max(
                minPollIntervalMs,
                (outcome.intervalSeconds || 5) * 1000,
              );
              pollTimer = globalThis.setTimeout(() => {
                void pollPendingNow(session.start.device_code);
              }, delayMs);
            }
            break;
          }
          case 'linked': {
            if (
              !disposed &&
              (await getCurrentControlEpoch()) === sessionEpoch
            ) {
              await syncBadgeGuarded(sessionEpoch);
            }
            break;
          }
          case 'offline': {
            if (
              !disposed &&
              !rescheduleNeeded &&
              (await getCurrentControlEpoch()) === sessionEpoch
            ) {
              const delayMs = Math.max(
                minPollIntervalMs,
                (session.start.interval_seconds || 5) * 1000,
              );
              pollTimer = globalThis.setTimeout(() => {
                void pollPendingNow(session.start.device_code);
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
        return {
          kind: 'outcome',
          deviceCode: session.start.device_code,
          outcome,
        };
      } finally {
        inFlightPromise = null;
        inFlightDeviceCode = null;
        if (!disposed && rescheduleNeeded) {
          const nextDeviceCode = pendingReplacementDeviceCode ?? undefined;
          rescheduleNeeded = false;
          pendingReplacementDeviceCode = null;
          clearPollTimer();
          void pollPendingNow(nextDeviceCode);
        }
      }
    };

    inFlightPromise = runPoll();
    return inFlightPromise;
  };

  void syncBadgeGuarded();
  void pollPendingNow();

  const onLifecycle = (): void => {
    void syncBadgeGuarded();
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
      void syncBadgeGuarded();
    }

    if (
      (areaName === 'session' || areaName === 'local') &&
      STORAGE_KEYS.pairingControlEpoch in changes
    ) {
      const nextEpoch = changes[STORAGE_KEYS.pairingControlEpoch]?.newValue;
      if (
        typeof nextEpoch === 'number' &&
        Number.isFinite(nextEpoch) &&
        nextEpoch > latestControlEpoch
      ) {
        latestControlEpoch = nextEpoch;
      }
    }

    if (
      (areaName === 'session' || areaName === 'local') &&
      STORAGE_KEYS.pendingPairing in changes
    ) {
      const change = changes[STORAGE_KEYS.pendingPairing];
      const newRecord = change?.newValue as
        | { start?: { device_code?: string } }
        | undefined;
      const newDeviceCode = newRecord?.start?.device_code;
      if (newDeviceCode) {
        if (inFlightPromise) {
          if (newDeviceCode !== inFlightDeviceCode) {
            rescheduleNeeded = true;
            pendingReplacementDeviceCode = newDeviceCode;
          }
        } else {
          void pollPendingNow(newDeviceCode);
        }
      } else {
        rescheduleNeeded = false;
        pendingReplacementDeviceCode = null;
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
        .then((result) => sendResponse({ ok: true, result }))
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
    pollPendingNow: () => pollPendingNow(),
    stop: () => {
      disposed = true;
      rescheduleNeeded = false;
      pendingReplacementDeviceCode = null;
      clearPollTimer();
      chromeApi?.runtime?.onStartup?.removeListener?.(onLifecycle);
      chromeApi?.runtime?.onInstalled?.removeListener?.(onLifecycle);
      chromeApi?.storage?.onChanged?.removeListener?.(onStorageChanged);
      chromeApi?.runtime?.onMessage?.removeListener?.(onMessage);
    },
  };
}
