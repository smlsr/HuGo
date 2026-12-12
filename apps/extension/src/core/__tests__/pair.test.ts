import { describe, expect, it, vi } from 'vitest';
import {
  DEVICE_LINK_PROOF_PREFIX,
  ExtensionPairingClient,
  InMemoryExtensionStorage,
  MemoryExtensionLogger,
  MemoryOriginPermissionManager,
  OriginPermissionDeniedError,
  readPairedDevice,
  readPendingPairing,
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
});
