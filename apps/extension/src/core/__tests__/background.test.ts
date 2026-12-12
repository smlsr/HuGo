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
  readPendingPairing,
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
});
