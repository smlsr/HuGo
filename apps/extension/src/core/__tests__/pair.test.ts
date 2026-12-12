import { describe, expect, it, vi } from 'vitest';
import {
  DEVICE_LINK_PROOF_PREFIX,
  ExtensionPairingClient,
  InMemoryExtensionStorage,
  MemoryExtensionLogger,
  readPairedDevice,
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
      };
    },
    randomIdempotencyKey() {
      return 'idem-test-key';
    },
  };
}

describe('EXT-SHELL one-time code pairing through /link', () => {
  it('AC2: pairs via one-time code through /link with Ed25519 proof signature and persists device credential', async () => {
    const storage = new InMemoryExtensionStorage();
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

    const firstPoll = await client.pollPairing(session);
    expect(firstPoll).toEqual({ kind: 'pending', intervalSeconds: 5 });

    const secondPoll = await client.pollPairing(session);
    expect(secondPoll.kind).toBe('linked');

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

  it('handles HTTP 410 expired and HTTP 401 refused pairing poll responses cleanly', async () => {
    const storage = new InMemoryExtensionStorage();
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
      fetchFn: fetchSpy,
      crypto: createDeterministicCrypto(),
    });

    const session = await client.startPairing({
      cloudBaseUrl: 'https://hugo.localtest.me',
    });

    const expired = await client.pollPairing(session);
    expect(expired.kind).toBe('expired');

    pollStatus = 401;
    const refused = await client.pollPairing(session);
    expect(refused.kind).toBe('refused');
  });
});
