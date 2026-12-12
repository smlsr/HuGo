import { describe, expect, it, vi } from 'vitest';
import {
  ChromeOriginPermissionManager,
  DEVICE_LINK_PROOF_PREFIX,
  ExtensionPairingClient,
  InMemoryExtensionStorage,
  MemoryExtensionLogger,
  MemoryOriginPermissionManager,
  OriginPermissionDeniedError,
  readPairedDevice,
  readPendingPairing,
  writePairedDevice,
  type PairingCrypto,
} from '../index.ts';

function createDeterministicCrypto(): PairingCrypto {
  return {
    async generateKeyPair() {
      return {
        publicKeyBase64: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=',
        async signProof(deviceCode: string) {
          return btoa(`${DEVICE_LINK_PROOF_PREFIX}${deviceCode}`);
        },
        async exportPrivateKey() {
          return btoa('deterministic-private-key');
        },
      };
    },
    async importKeyPair(publicKeyBase64: string, _privateKeyBase64: string) {
      return {
        publicKeyBase64,
        async signProof(deviceCode: string) {
          return btoa(`${DEVICE_LINK_PROOF_PREFIX}${deviceCode}`);
        },
        async exportPrivateKey() {
          return btoa('deterministic-private-key');
        },
      };
    },
    randomIdempotencyKey() {
      return 'idem-test-key';
    },
  };
}

function base64ToBytes(encoded: string): Uint8Array<ArrayBuffer> {
  const binary = atob(encoded);
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

describe('EXT-SHELL one-time code pairing through /link', () => {
  it('AC2: pairs via one-time code through /link with Ed25519 proof signature and persists device credential', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const logger = new MemoryExtensionLogger();
    const secretDeviceCode = 'dlink_secret_code_never_logged';
    const secretCredential = 'eyJhbGciOiJFZERTQSJ9.payload.sig_secret';

    let pollCount = 0;
    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      const body = (await req.json()) as Record<string, unknown>;

      if (req.url.endsWith('/api/v1/devices/link/start')) {
        expect(req.headers.get('Idempotency-Key')).toBeTruthy();
        expect(body.kind).toBe('companion');
        expect(typeof body.public_key).toBe('string');
        expect(typeof body.version).toBe('string');
        return new Response(
          JSON.stringify({
            device_code: secretDeviceCode,
            user_code: 'ABCD-2345',
            verification_url: 'https://hugo.localtest.me/link?code=ABCD-2345',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        pollCount += 1;
        expect(body.device_code).toBe(secretDeviceCode);
        expect(typeof body.signature).toBe('string');
        if (pollCount === 1) {
          return new Response(
            JSON.stringify({ status: 'pending', interval_seconds: 5 }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(
          JSON.stringify({
            status: 'linked',
            device_id: 'dev_01JEXTPAIR',
            account_id: 'acc_acme',
            account_slug: 'acme',
            credential: secretCredential,
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }

      return new Response('not found', { status: 404 });
    });

    const client = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      logger,
    });

    const session = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });
    expect(session.start.user_code).toBe('ABCD-2345');
    expect(session.verificationUrl).toBe(
      'https://hugo.localtest.me/link?code=ABCD-2345',
    );
    expect(await readPendingPairing(sessionStorage)).toBeDefined();

    const firstPoll = await client.pollPairing(session);
    expect(firstPoll).toEqual({ kind: 'pending', intervalSeconds: 5 });

    const secondPoll = await client.pollPairing(session);
    expect(secondPoll.kind).toBe('linked');

    // Pending private key material must be cleared once linked.
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();

    const stored = await readPairedDevice(storage);
    expect(stored?.device_id).toBe('dev_01JEXTPAIR');
    expect(stored?.account_id).toBe('acc_acme');
    expect(stored?.credential).toBe(secretCredential);

    // Logs must never leak device_code or credential.
    const serializedLogs = JSON.stringify(logger.entries);
    expect(serializedLogs).not.toContain(secretDeviceCode);
    expect(serializedLogs).not.toContain(secretCredential);

    await client.unpair();
    expect(await readPairedDevice(storage)).toBeUndefined();
  });

  it('persists Ed25519 pairing session across popup close/reopen, verifies re-imported signature, and clears keys on completion', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    let capturedPublicKeyBase64 = '';
    let capturedSignatureBase64 = '';

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      const body = (await req.json()) as Record<string, unknown>;
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        capturedPublicKeyBase64 = String(body.public_key);
        return new Response(
          JSON.stringify({
            device_code: 'dlink_resume_ed25519',
            user_code: 'RSM1-9876',
            verification_url: 'https://hugo.localtest.me/link?code=RSM1-9876',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        capturedSignatureBase64 = String(body.signature);
        return new Response(
          JSON.stringify({
            status: 'linked',
            device_id: 'dev_resumed',
            account_id: 'acc_acme',
            credential: 'resumed_jwt',
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response('not found', { status: 404 });
    });

    // Instance 1 (first popup open) starts pairing then disappears.
    const firstClient = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
    });
    await firstClient.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });

    // Instance 2 (reopened popup or background worker) resumes from sessionStorage.
    const secondClient = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
    });
    const resumed = await secondClient.resumePairing();
    expect(resumed).toBeDefined();
    expect(resumed?.start.user_code).toBe('RSM1-9876');

    const poll = await secondClient.pollPairing(resumed!);
    expect(poll.kind).toBe('linked');

    // Verify re-imported private key signed a cryptographically valid Ed25519 proof for the original public key.
    const pubKey = await crypto.subtle.importKey(
      'raw',
      base64ToBytes(capturedPublicKeyBase64),
      'Ed25519',
      true,
      ['verify'],
    );
    const valid = await crypto.subtle.verify(
      'Ed25519',
      pubKey,
      base64ToBytes(capturedSignatureBase64),
      new TextEncoder().encode(`${DEVICE_LINK_PROOF_PREFIX}dlink_resume_ed25519`),
    );
    expect(valid).toBe(true);
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();
  });

  it('requests origin host permission before starting pairing and refuses without fetch when denied', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const logger = new MemoryExtensionLogger();
    const fetchSpy = vi.fn<typeof fetch>();
    const permissions = new MemoryOriginPermissionManager({
      allowRequests: false,
    });

    const client = new ExtensionPairingClient({
      storage,
      sessionStorage,
      permissions,
      fetchFn: fetchSpy,
      logger,
    });

    await expect(
      client.startPairing({ cloudBaseUrl: 'https://cloud.example.test' }),
    ).rejects.toBeInstanceOf(OriginPermissionDeniedError);

    expect(permissions.requestedOrigins).toEqual(['https://cloud.example.test/*']);
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();
    expect(logger.entries.some((e) => e.outcome === 'permission_denied')).toBe(
      true,
    );
  });

  it('handles HTTP 410 expired, HTTP 401 refused, and cancelPairing by wiping pending session keys', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    let pollStatus = 410;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_expired_test',
            user_code: 'WXYZ-6789',
            verification_url: 'https://hugo.localtest.me/link?code=WXYZ-6789',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ code: 'link_error' }), {
        status: pollStatus,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const client = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      crypto: createDeterministicCrypto(),
    });

    const session = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });
    expect(await readPendingPairing(sessionStorage)).toBeDefined();

    const expired = await client.pollPairing(session);
    expect(expired.kind).toBe('expired');
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();

    const session2 = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });
    pollStatus = 401;
    const refused = await client.pollPairing(session2);
    expect(refused.kind).toBe('refused');
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();

    await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });
    expect(await readPendingPairing(sessionStorage)).toBeDefined();
    await client.cancelPairing();
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();
  });

  it('treats racing 401 on single-use device_code as linked when another poller already saved pairedDevice', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    let linkConsumed = false;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_single_use',
            user_code: 'RACE-1111',
            verification_url: 'https://hugo.localtest.me/link?code=RACE-1111',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        if (!linkConsumed) {
          linkConsumed = true;
          return new Response(
            JSON.stringify({
              status: 'linked',
              device_id: 'dev_race_winner',
              account_id: 'acc_acme',
              credential: 'winner_jwt',
              token_type: 'Bearer',
              expires_at: '2099-01-01T00:00:00Z',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        // Server deletes device_code once linked; loser poll receives HTTP 401.
        return new Response(JSON.stringify({ code: 'invalid_credentials' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('not found', { status: 404 });
    });

    const bgClient = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      crypto: createDeterministicCrypto(),
    });
    const popupClient = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      crypto: createDeterministicCrypto(),
    });

    const session = await popupClient.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });

    // Both clients poll concurrently on the same single-use device_code.
    const [bgOutcome, popupOutcome] = await Promise.all([
      bgClient.pollPairing(session),
      popupClient.pollPairing(session),
    ]);

    expect(bgOutcome.kind).toBe('linked');
    expect(popupOutcome.kind).toBe('linked');
    expect((await readPairedDevice(storage))?.device_id).toBe('dev_race_winner');
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();
  });

  it('recognizes already-linked pairedDevice immediately when linked_at >= startedAt even before pendingPairing finishes clearing', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    let nowMs = Date.parse('2026-12-12T12:00:00.000Z');
    let pollCalls = 0;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_early_paired',
            user_code: 'FAST-7777',
            verification_url: 'https://hugo.localtest.me/link?code=FAST-7777',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      pollCalls += 1;
      return new Response(JSON.stringify({ code: 'invalid_credentials' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const client = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      crypto: createDeterministicCrypto(),
      now: () => nowMs,
    });

    const session = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });

    // Simulate winner writing pairedDevice at T >= startedAt while pendingPairing
    // for the same device_code has not finished clearing yet.
    nowMs += 500;
    await writePairedDevice(storage, {
      device_id: 'dev_written_first',
      account_id: 'acc_acme',
      credential: 'fresh_jwt',
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: new Date(nowMs).toISOString(),
    });
    expect(await readPendingPairing(sessionStorage, nowMs)).toBeDefined();

    const outcome = await client.pollPairing(session);
    expect(outcome.kind).toBe('linked');
    if (outcome.kind === 'linked') {
      expect(outcome.device.device_id).toBe('dev_written_first');
    }
    expect(pollCalls).toBe(0);
  });

  it('persists single-use linked credential even if passive local clock expiry cleared pendingPairing while poll was in flight', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    let nowMs = Date.parse('2026-12-12T12:00:00.000Z');
    let releasePoll: ((res: Response) => void) | undefined;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_passive_skew',
            user_code: 'SKEW-8888',
            verification_url: 'https://hugo.localtest.me/link?code=SKEW-8888',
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

    const client = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      crypto: createDeterministicCrypto(),
      now: () => nowMs,
    });

    const session = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });
    const pollPromise = client.pollPairing(session);
    await vi.waitFor(() => {
      expect(releasePoll).toBeDefined();
    });

    // Passive local clock expiry clears pendingPairing while the HTTP poll is in flight
    // (must NOT bump pairingControlEpoch).
    nowMs = Date.parse('2026-12-12T12:10:05.000Z');
    expect(await readPendingPairing(sessionStorage, nowMs)).toBeUndefined();

    // Server returns single-use linked credential -> must still be saved, never dropped!
    releasePoll!(
      new Response(
        JSON.stringify({
          status: 'linked',
          device_id: 'dev_single_use_saved',
          account_id: 'acc_acme',
          credential: 'single_use_jwt_preserved',
          token_type: 'Bearer',
          expires_at: '2099-01-01T00:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );

    const outcome = await pollPromise;
    expect(outcome.kind).toBe('linked');
    expect(outcome.stale).toBeUndefined();
    const stored = await readPairedDevice(storage, nowMs);
    expect(stored?.device_id).toBe('dev_single_use_saved');
    expect(stored?.credential).toBe('single_use_jwt_preserved');
  });

  it('discards in-flight linked response as stale when unpair or cancelPairing bumps controlEpoch mid-flight', async () => {
    for (const action of ['cancel', 'unpair'] as const) {
      const storage = new InMemoryExtensionStorage();
      const sessionStorage = new InMemoryExtensionStorage();
      let releasePoll: ((res: Response) => void) | undefined;

      const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
        const req = input instanceof Request ? input : new Request(input, init);
        if (req.url.endsWith('/api/v1/devices/link/start')) {
          return new Response(
            JSON.stringify({
              device_code: `dlink_${action}_race`,
              user_code: 'RACE-9999',
              verification_url: 'https://hugo.localtest.me/link?code=RACE-9999',
              expires_at: '2099-01-01T00:10:00Z',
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

      const client = new ExtensionPairingClient({
        storage,
        sessionStorage,
        fetchFn: fetchSpy,
        crypto: createDeterministicCrypto(),
      });

      const session = await client.startPairing({
        cloudBaseUrl: 'https://hugo.localtest.me',
      });
      const pollPromise = client.pollPairing(session);
      await vi.waitFor(() => {
        expect(releasePoll).toBeDefined();
      });

      if (action === 'cancel') {
        await client.cancelPairing();
      } else {
        await client.unpair();
      }

      releasePoll!(
        new Response(
          JSON.stringify({
            status: 'linked',
            device_id: `dev_should_not_persist_${action}`,
            account_id: 'acc_acme',
            credential: 'discarded_jwt',
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        ),
      );

      const outcome = await pollPromise;
      expect(outcome.stale).toBe(true);
      expect(await readPairedDevice(storage)).toBeUndefined();
      expect(await readPendingPairing(sessionStorage)).toBeUndefined();
    }
  });

  it('never wipes a newer replacement pendingPairing when a stale in-flight poll completes or fails', async () => {
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    let startCounter = 0;
    let releaseStalePoll: ((res: Response) => void) | undefined;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        startCounter += 1;
        return new Response(
          JSON.stringify({
            device_code: `dlink_gen_${startCounter}`,
            user_code: `GEN${startCounter}-000${startCounter}`,
            verification_url: `https://hugo.localtest.me/link?code=GEN${startCounter}-000${startCounter}`,
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        const body = (await req.json()) as { device_code?: string };
        if (body.device_code === 'dlink_gen_1') {
          return new Promise<Response>((resolve) => {
            releaseStalePoll = resolve;
          });
        }
      }
      return new Response('not found', { status: 404 });
    });

    const client = new ExtensionPairingClient({
      storage,
      sessionStorage,
      fetchFn: fetchSpy,
      crypto: createDeterministicCrypto(),
    });

    const session1 = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });
    const stalePollPromise = client.pollPairing(session1);

    await vi.waitFor(() => {
      expect(releaseStalePoll).toBeDefined();
    });

    // User replaces session 1 with session 2 while session 1's poll is in flight.
    const session2 = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });
    expect(session2.start.device_code).toBe('dlink_gen_2');

    // Stale poll fails with HTTP 410 (or 401): must NOT wipe session 2 from sessionStorage.
    releaseStalePoll!(
      new Response(JSON.stringify({ code: 'link_expired' }), {
        status: 410,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    const staleOutcome = await stalePollPromise;
    expect(staleOutcome.kind).toBe('expired');

    const stillPending = await readPendingPairing(sessionStorage);
    expect(stillPending?.start.device_code).toBe('dlink_gen_2');
    expect(stillPending?.start.user_code).toBe('GEN2-0002');
  });

  it('calls chrome.permissions.request synchronously without awaiting contains() first to preserve user gesture', async () => {
    const containsSpy = vi.fn(() => Promise.resolve(false));
    const requestSpy = vi.fn(() => Promise.resolve(true));
    const originalChrome = (globalThis as { chrome?: unknown }).chrome;
    (globalThis as { chrome?: unknown }).chrome = {
      permissions: {
        contains: containsSpy,
        request: requestSpy,
      },
    };
    try {
      const manager = new ChromeOriginPermissionManager();
      const promise = manager.requestOriginPermission(
        'https://hugo.localtest.me',
      );
      // request() must have been invoked synchronously before awaiting the promise.
      expect(requestSpy).toHaveBeenCalledTimes(1);
      expect(requestSpy).toHaveBeenCalledWith({
        origins: ['https://hugo.localtest.me/*'],
      });
      expect(containsSpy).not.toHaveBeenCalled();
      expect(await promise).toBe(true);
    } finally {
      if (originalChrome === undefined) {
        delete (globalThis as { chrome?: unknown }).chrome;
      } else {
        (globalThis as { chrome?: unknown }).chrome = originalChrome;
      }
    }
  });
});
