import { describe, expect, it, vi } from 'vitest';
import {
  ExtensionConnection,
  ExtensionPairingClient,
  InMemoryExtensionStorage,
  STORAGE_KEYS,
  UnavailableNativeMessagingTransport,
  clearPairedDevice,
  readLastPairingOutcome,
  readPairedDevice,
  readPairingControlEpoch,
  readPendingPairing,
  readRawPendingPairing,
  registerBackgroundRuntime,
  writePairedDevice,
  type BackgroundChromeApi,
  type PollPairingResult,
  type StorageChangeMap,
  type StorageChangedListener,
} from '../index.ts';

function createFakeBackgroundChrome() {
  const badgeHistory: string[] = [];
  const startupListeners: Array<() => void> = [];
  const installedListeners: Array<() => void> = [];
  const storageListeners: StorageChangedListener[] = [];
  const messageListeners: Array<
    (
      message: unknown,
      sender: unknown,
      sendResponse: (response: unknown) => void,
    ) => boolean | void
  > = [];

  const chromeApi: BackgroundChromeApi = {
    action: {
      setBadgeText: ({ text }) => {
        badgeHistory.push(text);
      },
    },
    runtime: {
      onStartup: {
        addListener: (fn) => startupListeners.push(fn),
      },
      onInstalled: {
        addListener: (fn) => installedListeners.push(fn),
      },
      onMessage: {
        addListener: (fn) => messageListeners.push(fn),
      },
    },
    storage: {
      onChanged: {
        addListener: (fn) => storageListeners.push(fn),
      },
    },
  };

  return {
    chromeApi,
    badgeHistory,
    emitStartup() {
      for (const listener of startupListeners) {
        listener();
      }
    },
    emitStorageChange(changes: StorageChangeMap, areaName: string) {
      for (const listener of storageListeners) {
        listener(changes, areaName);
      }
    },
    sendMessage<T = unknown>(message: unknown): Promise<T> {
      return new Promise<T>((resolve, reject) => {
        let handled = false;
        for (const listener of messageListeners) {
          const isAsync = listener(message, {}, (resp) => {
            handled = true;
            resolve(resp as T);
          });
          if (isAsync) {
            handled = true;
          }
        }
        if (!handled) {
          reject(new Error('No message listener handled message'));
        }
      });
    },
  };
}

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 10; i += 1) {
    await Promise.resolve();
  }
}

describe('EXT-SHELL background service worker runtime', () => {
  it('updates toolbar badge live via chrome.storage.onChanged on pair, unpair, and 401 credential clear', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const fake = createFakeBackgroundChrome();

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
    });
    const pairing = new ExtensionPairingClient({ storage, sessionStorage });

    const handle = registerBackgroundRuntime({
      connection,
      pairing,
      chromeApi: fake.chromeApi,
    });
    try {
      await flushMicrotasks();
      expect(fake.badgeHistory.at(-1)).toBe('PAIR');

      // Pairing writes pairedDevice into local storage -> badge transitions to CLD.
      const record = {
        device_id: 'dev_bg',
        account_id: 'acc_acme',
        credential: 'jwt_bg',
        token_type: 'Bearer',
        expires_at: '2099-01-01T00:00:00Z',
        cloud_base_url: 'https://hugo.localtest.me',
        linked_at: '2026-12-12T00:00:00Z',
      };
      await writePairedDevice(storage, record);
      fake.emitStorageChange(
        { [STORAGE_KEYS.pairedDevice]: { newValue: record } },
        'local',
      );
      await flushMicrotasks();
      expect(fake.badgeHistory.at(-1)).toBe('CLD');

      // Unpairing or 401 revocation removes pairedDevice -> badge returns to PAIR.
      await clearPairedDevice(storage);
      fake.emitStorageChange(
        { [STORAGE_KEYS.pairedDevice]: { oldValue: record, newValue: undefined } },
        'local',
      );
      await flushMicrotasks();
      expect(fake.badgeHistory.at(-1)).toBe('PAIR');
    } finally {
      handle.stop();
    }
  });

  it('completes persisted pairing in background after popup closes and updates badge to CLD', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const fake = createFakeBackgroundChrome();

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_bg_complete',
            user_code: 'BG01-2345',
            verification_url: 'https://hugo.localtest.me/link?code=BG01-2345',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        return new Response(
          JSON.stringify({
            status: 'linked',
            device_id: 'dev_bg_linked',
            account_id: 'acc_acme',
            credential: 'bg_device_jwt',
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
    });

    const handle = registerBackgroundRuntime({
      connection,
      pairing,
      chromeApi: fake.chromeApi,
    });
    try {
      await flushMicrotasks();
      expect(fake.badgeHistory.at(-1)).toBe('PAIR');

      // Popup starts pairing, writes pendingPairing to sessionStorage, then closes.
      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const pending = await readPendingPairing(sessionStorage);
      expect(pending).toBeDefined();

      fake.emitStorageChange(
        { [STORAGE_KEYS.pendingPairing]: { newValue: pending } },
        'session',
      );
      await vi.waitFor(async () => {
        expect(await readPairedDevice(storage)).toBeDefined();
      });

      expect((await readPairedDevice(storage))?.device_id).toBe('dev_bg_linked');
      expect(await readPendingPairing(sessionStorage)).toBeUndefined();
      expect(fake.badgeHistory.at(-1)).toBe('CLD');
    } finally {
      handle.stop();
    }
  });

  it('reschedules immediately when a replacement pendingPairing arrives while a prior background poll is in flight', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const fake = createFakeBackgroundChrome();

    let startSeq = 0;
    let releaseFirstPoll: ((res: Response) => void) | undefined;
    const polledDeviceCodes: string[] = [];

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        startSeq += 1;
        return new Response(
          JSON.stringify({
            device_code: `dlink_bg_${startSeq}`,
            user_code: `BG0${startSeq}-1234`,
            verification_url: `https://hugo.localtest.me/link?code=BG0${startSeq}-1234`,
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        const body = (await req.json()) as { device_code?: string };
        polledDeviceCodes.push(body.device_code ?? '');
        if (body.device_code === 'dlink_bg_1') {
          return new Promise<Response>((resolve) => {
            releaseFirstPoll = resolve;
          });
        }
        if (body.device_code === 'dlink_bg_2') {
          return new Response(
            JSON.stringify({
              status: 'linked',
              device_id: 'dev_bg_replacement',
              account_id: 'acc_acme',
              credential: 'replacement_jwt',
              token_type: 'Bearer',
              expires_at: '2099-01-01T00:00:00Z',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
    });

    const handle = registerBackgroundRuntime({
      connection,
      pairing,
      chromeApi: fake.chromeApi,
    });
    try {
      await flushMicrotasks();

      // Start session 1 and trigger background poll; hold its fetch in flight.
      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const firstPending = await readPendingPairing(sessionStorage);
      fake.emitStorageChange(
        { [STORAGE_KEYS.pendingPairing]: { newValue: firstPending } },
        'session',
      );
      await vi.waitFor(() => {
        expect(releaseFirstPoll).toBeDefined();
      });

      // Start replacement session 2 while session 1's poll is still in flight.
      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const secondPending = await readPendingPairing(sessionStorage);
      expect(secondPending?.start.device_code).toBe('dlink_bg_2');
      fake.emitStorageChange(
        {
          [STORAGE_KEYS.pendingPairing]: {
            oldValue: firstPending,
            newValue: secondPending,
          },
        },
        'session',
      );

      // Fail stale session 1 poll with HTTP 410; background must preserve session 2 and immediately poll it.
      releaseFirstPoll!(
        new Response(JSON.stringify({ code: 'link_expired' }), {
          status: 410,
          headers: { 'Content-Type': 'application/json' },
        }),
      );

      await vi.waitFor(async () => {
        expect((await readPairedDevice(storage))?.device_id).toBe(
          'dev_bg_replacement',
        );
      });
      expect(polledDeviceCodes).toEqual(['dlink_bg_1', 'dlink_bg_2']);
      expect(await readPendingPairing(sessionStorage)).toBeUndefined();
      expect(fake.badgeHistory.at(-1)).toBe('CLD');
      const lastOutcome = await readLastPairingOutcome(sessionStorage);
      expect(lastOutcome?.device_code).toBe('dlink_bg_2');
      expect(lastOutcome?.status).toBe('linked');
    } finally {
      handle.stop();
    }
  });

  it('coalesces concurrent hugo.ext.pair_poll and lifecycle triggers for the same device_code into one HTTP poll and persists terminal outcome', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const fake = createFakeBackgroundChrome();

    let pollCount = 0;
    let releasePoll: ((res: Response) => void) | undefined;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_coalesce_1',
            user_code: 'COAL-9999',
            verification_url: 'https://hugo.localtest.me/link?code=COAL-9999',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        pollCount += 1;
        return new Promise<Response>((resolve) => {
          releasePoll = resolve;
        });
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
    });

    const handle = registerBackgroundRuntime({
      connection,
      pairing,
      chromeApi: fake.chromeApi,
    });
    try {
      await flushMicrotasks();

      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const pending = await readPendingPairing(sessionStorage);
      fake.emitStorageChange(
        { [STORAGE_KEYS.pendingPairing]: { newValue: pending } },
        'session',
      );
      await vi.waitFor(() => {
        expect(releasePoll).toBeDefined();
      });

      // Concurrent manual poll messages, startup event, and duplicate storage event for the SAME device_code
      // must all coalesce onto the single in-flight promise without firing a second HTTP poll.
      const msg1 = fake.sendMessage<{ ok: boolean; result: PollPairingResult }>({
        type: 'hugo.ext.pair_poll',
      });
      const msg2 = fake.sendMessage<{ ok: boolean; result: PollPairingResult }>({
        type: 'hugo.ext.pair_poll',
      });
      fake.emitStartup();
      fake.emitStorageChange(
        { [STORAGE_KEYS.pendingPairing]: { newValue: pending } },
        'session',
      );

      releasePoll!(
        new Response(JSON.stringify({ code: 'link_expired' }), {
          status: 410,
          headers: { 'Content-Type': 'application/json' },
        }),
      );

      const [r1, r2] = await Promise.all([msg1, msg2]);
      await flushMicrotasks();

      expect(pollCount).toBe(1);
      expect(r1.ok).toBe(true);
      expect(r2.ok).toBe(true);
      expect(r1.result.kind).toBe('outcome');
      if (r1.result.kind === 'outcome') {
        expect(r1.result.deviceCode).toBe('dlink_coalesce_1');
        expect(r1.result.outcome.kind).toBe('expired');
      }

      const persisted = await readLastPairingOutcome(sessionStorage);
      expect(persisted?.device_code).toBe('dlink_coalesce_1');
      expect(persisted?.status).toBe('expired');
      expect(persisted?.message).toContain('expired');
    } finally {
      handle.stop();
    }
  });

  it('records expired in lastPairingOutcome when local clock passes expires_at instead of silently returning idle', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const fake = createFakeBackgroundChrome();
    let nowMs = Date.parse('2026-12-12T12:00:00.000Z');
    let pollCalls = 0;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_local_exp',
            user_code: 'EXP1-1234',
            verification_url: 'https://hugo.localtest.me/link?code=EXP1-1234',
            expires_at: '2026-12-12T12:10:00.000Z',
            expires_in: 600,
            interval_seconds: 60,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        pollCalls += 1;
        return new Response(
          JSON.stringify({ status: 'pending', interval_seconds: 60 }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      now: () => nowMs,
    });

    const handle = registerBackgroundRuntime({
      connection,
      pairing,
      chromeApi: fake.chromeApi,
    });
    try {
      await flushMicrotasks();

      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const firstResult = await handle.pollPendingNow();
      expect(firstResult.kind).toBe('outcome');
      expect((await readLastPairingOutcome(sessionStorage))?.status).toBe(
        'pending',
      );
      expect(pollCalls).toBe(1);

      // Advance local clock past expires_at; next poll must detect local expiry,
      // clear pendingPairing, overwrite prior pending outcome with expired, and avoid HTTP poll.
      nowMs = Date.parse('2026-12-12T12:11:00.000Z');
      const expiredResult = await handle.pollPendingNow();
      expect(expiredResult.kind).toBe('outcome');
      if (expiredResult.kind === 'outcome') {
        expect(expiredResult.deviceCode).toBe('dlink_local_exp');
        expect(expiredResult.outcome.kind).toBe('expired');
      }
      expect(pollCalls).toBe(1);
      expect(await readRawPendingPairing(sessionStorage)).toBeUndefined();

      const persisted = await readLastPairingOutcome(sessionStorage);
      expect(persisted?.device_code).toBe('dlink_local_exp');
      expect(persisted?.status).toBe('expired');
      expect(persisted?.message).toBe(
        'Pairing code expired. Request a new code to continue.',
      );
    } finally {
      handle.stop();
    }
  });

  it('never overwrites cancelled or unpaired state or schedules retry timers when an in-flight poll finishes after cancelPairing/unpair', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const fake = createFakeBackgroundChrome();

    let startSeq = 0;
    let pollCalls = 0;
    let releasePoll: ((res: Response) => void) | undefined;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        startSeq += 1;
        return new Response(
          JSON.stringify({
            device_code: `dlink_cancel_${startSeq}`,
            user_code: `CNL${startSeq}-5678`,
            verification_url: `https://hugo.localtest.me/link?code=CNL${startSeq}-5678`,
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 1,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        pollCalls += 1;
        return new Promise<Response>((resolve) => {
          releasePoll = resolve;
        });
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
    });

    const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout');
    const handle = registerBackgroundRuntime({
      connection,
      pairing,
      chromeApi: fake.chromeApi,
      minPollIntervalMs: 50,
    });
    try {
      await flushMicrotasks();

      // Case 1: cancelPairing() while non-terminal `pending` poll is in flight.
      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const pending1 = await readPendingPairing(sessionStorage);
      fake.emitStorageChange(
        { [STORAGE_KEYS.pendingPairing]: { newValue: pending1 } },
        'session',
      );
      await vi.waitFor(() => {
        expect(releasePoll).toBeDefined();
      });

      const timersBeforeCancel = setTimeoutSpy.mock.calls.length;
      await pairing.cancelPairing();
      fake.emitStorageChange(
        {
          [STORAGE_KEYS.pendingPairing]: {
            oldValue: pending1,
            newValue: undefined,
          },
        },
        'session',
      );

      releasePoll!(
        new Response(
          JSON.stringify({ status: 'pending', interval_seconds: 1 }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );
      await flushMicrotasks();

      expect(await readLastPairingOutcome(sessionStorage)).toBeUndefined();
      expect(await readRawPendingPairing(sessionStorage)).toBeUndefined();
      expect(setTimeoutSpy.mock.calls.length).toBe(timersBeforeCancel);
      expect(pollCalls).toBe(1);

      // Case 2: unpair() while terminal `linked` poll is in flight must not write pairedDevice or outcome.
      releasePoll = undefined;
      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const pending2 = await readPendingPairing(sessionStorage);
      fake.emitStorageChange(
        { [STORAGE_KEYS.pendingPairing]: { newValue: pending2 } },
        'session',
      );
      await vi.waitFor(() => {
        expect(releasePoll).toBeDefined();
      });

      await pairing.unpair();
      fake.emitStorageChange(
        {
          [STORAGE_KEYS.pendingPairing]: {
            oldValue: pending2,
            newValue: undefined,
          },
        },
        'session',
      );

      releasePoll!(
        new Response(
          JSON.stringify({
            status: 'linked',
            device_id: 'dev_stale_after_unpair',
            account_id: 'acc_acme',
            credential: 'stale_jwt',
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );
      await flushMicrotasks();

      expect(await readLastPairingOutcome(sessionStorage)).toBeUndefined();
      expect(await readPairedDevice(storage)).toBeUndefined();
      expect(fake.badgeHistory.at(-1)).toBe('PAIR');
    } finally {
      handle.stop();
      setTimeoutSpy.mockRestore();
    }
  });

  it('preserves linked credential when passive expiry clears pendingPairing mid-flight, while keeping state cleared on concurrent cancel/unpair across linked, expired, and refused', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const fake = createFakeBackgroundChrome();
    let nowMs = Date.parse('2026-12-12T12:00:00.000Z');
    let startSeq = 0;
    let releasePoll: ((res: Response) => void) | undefined;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        startSeq += 1;
        return new Response(
          JSON.stringify({
            device_code: `dlink_epoch_${startSeq}`,
            user_code: `EPC${startSeq}-1234`,
            verification_url: `https://hugo.localtest.me/link?code=EPC${startSeq}-1234`,
            expires_at: '2026-12-12T12:10:00.000Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        return new Promise<Response>((resolve) => {
          releasePoll = resolve;
        });
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      now: () => nowMs,
    });

    const handle = registerBackgroundRuntime({
      connection,
      pairing,
      chromeApi: fake.chromeApi,
    });
    try {
      await flushMicrotasks();

      // 1. Passive local clock expiry clears pendingPairing mid-flight (NO controlEpoch bump):
      // server returns single-use `linked` -> credential, outcome, and CLD badge MUST persist.
      await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
      const pendingPassive = await readPendingPairing(sessionStorage, nowMs);
      fake.emitStorageChange(
        {
          [STORAGE_KEYS.pairingControlEpoch]: {
            newValue: await readPairingControlEpoch(sessionStorage),
          },
          [STORAGE_KEYS.pendingPairing]: { newValue: pendingPassive },
        },
        'session',
      );
      await vi.waitFor(() => {
        expect(releasePoll).toBeDefined();
      });

      // Local clock skew triggers passive removal of pendingPairing and storage event.
      nowMs = Date.parse('2026-12-12T12:10:05.000Z');
      expect(await readPendingPairing(sessionStorage, nowMs)).toBeUndefined();
      fake.emitStorageChange(
        {
          [STORAGE_KEYS.pendingPairing]: {
            oldValue: pendingPassive,
            newValue: undefined,
          },
        },
        'session',
      );

      releasePoll!(
        new Response(
          JSON.stringify({
            status: 'linked',
            device_id: 'dev_bg_passive_ok',
            account_id: 'acc_acme',
            credential: 'bg_single_use_jwt',
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );
      await vi.waitFor(async () => {
        expect((await readPairedDevice(storage, nowMs))?.device_id).toBe(
          'dev_bg_passive_ok',
        );
      });
      expect((await readLastPairingOutcome(sessionStorage))?.status).toBe(
        'linked',
      );
      expect(fake.badgeHistory.at(-1)).toBe('CLD');

      // Reset clock & unpair cleanly before testing explicit cancel/unpair during terminal outcomes.
      nowMs = Date.parse('2026-12-12T12:00:00.000Z');
      await pairing.unpair();
      fake.emitStorageChange(
        { [STORAGE_KEYS.pairedDevice]: { newValue: undefined } },
        'local',
      );
      await flushMicrotasks();
      expect(fake.badgeHistory.at(-1)).toBe('PAIR');

      // 2. Concurrent cancelPairing / unpair during terminal `linked` (200), `expired` (410),
      // and `refused` (401) polls must NEVER write pairedDevice, lastPairingOutcome, or alter PAIR badge.
      const terminalCases: Array<{
        response: () => Response;
        action: 'cancel' | 'unpair';
      }> = [
        {
          response: () =>
            new Response(
              JSON.stringify({
                status: 'linked',
                device_id: 'dev_bg_canceled_linked',
                account_id: 'acc_acme',
                credential: 'discarded_bg_jwt',
                token_type: 'Bearer',
                expires_at: '2099-01-01T00:00:00Z',
              }),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            ),
          action: 'unpair',
        },
        {
          response: () =>
            new Response(JSON.stringify({ code: 'link_expired' }), {
              status: 410,
              headers: { 'Content-Type': 'application/json' },
            }),
          action: 'cancel',
        },
        {
          response: () =>
            new Response(JSON.stringify({ code: 'invalid_credentials' }), {
              status: 401,
              headers: { 'Content-Type': 'application/json' },
            }),
          action: 'unpair',
        },
      ];
      for (const tc of terminalCases) {
        releasePoll = undefined;
        await pairing.startPairing({ cloudBaseUrl: 'https://hugo.localtest.me' });
        const pending = await readPendingPairing(sessionStorage, nowMs);
        fake.emitStorageChange(
          {
            [STORAGE_KEYS.pairingControlEpoch]: {
              newValue: await readPairingControlEpoch(sessionStorage),
            },
            [STORAGE_KEYS.pendingPairing]: { newValue: pending },
          },
          'session',
        );
        await vi.waitFor(() => {
          expect(releasePoll).toBeDefined();
        });

        if (tc.action === 'cancel') {
          await pairing.cancelPairing();
        } else {
          await pairing.unpair();
        }
        fake.emitStorageChange(
          {
            [STORAGE_KEYS.pairingControlEpoch]: {
              newValue: await readPairingControlEpoch(sessionStorage),
            },
            [STORAGE_KEYS.pendingPairing]: {
              oldValue: pending,
              newValue: undefined,
            },
          },
          'session',
        );

        releasePoll!(tc.response());
        await flushMicrotasks();

        expect(await readLastPairingOutcome(sessionStorage)).toBeUndefined();
        expect(await readPairedDevice(storage, nowMs)).toBeUndefined();
        expect(fake.badgeHistory.at(-1)).toBe('PAIR');
      }
    } finally {
      handle.stop();
    }
  });
});
