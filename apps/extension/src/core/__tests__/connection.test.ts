import { describe, expect, it, vi } from 'vitest';
import {
  ExtensionConnection,
  InMemoryExtensionStorage,
  MemoryExtensionLogger,
  MemoryOriginPermissionManager,
  NATIVE_HOST_NAME,
  UnavailableNativeMessagingTransport,
  writePairedDevice,
  type NativeHostRequest,
  type NativeHostResponse,
  type NativeMessagingTransport,
} from '../index.ts';

const SEEDED_BOTS = [
  { id: 'atlas', name: 'Atlas' },
  { id: 'scout', name: 'Scout' },
  { id: 'ledger', name: 'Ledger' },
  { id: 'relay', name: 'Relay' },
];

class FakeNativeTransport implements NativeMessagingTransport {
  readonly sent: Array<{ hostName: string; message: NativeHostRequest }> = [];
  private readonly responder: (
    req: NativeHostRequest,
  ) => Promise<NativeHostResponse<unknown>>;

  constructor(
    responder: (req: NativeHostRequest) => Promise<NativeHostResponse<unknown>>,
  ) {
    this.responder = responder;
  }

  async send<T = unknown>(
    hostName: string,
    message: NativeHostRequest,
  ): Promise<NativeHostResponse<T>> {
    this.sent.push({ hostName, message });
    return (await this.responder(message)) as NativeHostResponse<T>;
  }
}

describe('EXT-SHELL connection selection and fallback', () => {
  it('AC1: connects by native messaging when local hugod is reachable and lists seeded bots', async () => {
    const storage = new InMemoryExtensionStorage();
    const logger = new MemoryExtensionLogger();
    const fetchSpy = vi.fn<typeof fetch>();

    const nativeTransport = new FakeNativeTransport(async (req) => {
      if (req.type === 'ping') {
        return {
          id: req.id,
          ok: true,
          status: 200,
          version: '0.1.0.42.abcdef123',
        };
      }
      if (req.type === 'api' && req.method === 'GET' && req.path === '/api/v1/bots') {
        return {
          id: req.id,
          ok: true,
          status: 200,
          body: { items: SEEDED_BOTS },
        };
      }
      return { id: req.id, ok: false, status: 404 };
    });

    const conn = new ExtensionConnection({
      storage,
      nativeTransport,
      fetchFn: fetchSpy,
      logger,
    });

    const result = await conn.listBots();
    expect(result.kind).toBe('ok');
    if (result.kind !== 'ok') {
      throw new Error('expected ok result');
    }
    expect(result.connection.mode).toBe('native');
    expect(result.bots.map((b) => b.id)).toEqual([
      'atlas',
      'scout',
      'ledger',
      'relay',
    ]);
    expect(nativeTransport.sent.every((s) => s.hostName === NATIVE_HOST_NAME)).toBe(
      true,
    );
    expect(fetchSpy).not.toHaveBeenCalled();

    // Verify structured ext.ext_shell logs carry version and commit.
    expect(logger.entries.length).toBeGreaterThanOrEqual(2);
    for (const entry of logger.entries) {
      expect(entry.event).toBe('ext.ext_shell');
      expect(entry.version).toMatch(/^\d+\.\d+\.\d+\.\d+\.[0-9a-zA-Z]+$/);
      expect(entry.commit.length).toBeGreaterThan(0);
    }
  });

  it('AC2: returns unpaired with zero bot data when hugod is unavailable and no pairing exists', async () => {
    const storage = new InMemoryExtensionStorage();
    const logger = new MemoryExtensionLogger();
    const fetchSpy = vi.fn<typeof fetch>();

    const conn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
      logger,
    });

    const result = await conn.listBots();
    expect(result.kind).toBe('unpaired');
    expect(result.bots).toEqual([]);
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(logger.entries.some((e) => e.outcome === 'unpaired')).toBe(true);
  });

  it('falls back to HuGo Cloud with paired device token when native host is absent', async () => {
    const storage = new InMemoryExtensionStorage();
    const logger = new MemoryExtensionLogger();
    const secretToken = 'hugo_device_jwt_secret_never_logged';

    await writePairedDevice(storage, {
      device_id: 'dev_01JEXT',
      account_id: 'acc_acme',
      account_slug: 'acme',
      credential: secretToken,
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: '2026-12-12T00:00:00Z',
    });

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      expect(req.url).toBe('https://hugo.localtest.me/api/v1/bots');
      expect(req.headers.get('Authorization')).toBe(`Bearer ${secretToken}`);
      expect(req.headers.get('X-Hugo-Platform')).toBe('extension');
      expect(req.headers.get('X-Hugo-Client-Version')).toBeTruthy();
      return new Response(JSON.stringify({ items: SEEDED_BOTS }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const conn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
      logger,
    });

    const result = await conn.listBots();
    expect(result.kind).toBe('ok');
    if (result.kind !== 'ok') {
      throw new Error('expected ok result');
    }
    expect(result.connection.mode).toBe('cloud');
    expect(result.bots.map((b) => b.id)).toEqual([
      'atlas',
      'scout',
      'ledger',
      'relay',
    ]);

    // Secrets must never appear in structured logs.
    const serializedLogs = JSON.stringify(logger.entries);
    expect(serializedLogs).not.toContain(secretToken);
  });

  it('clears revoked cloud device credential on HTTP 401 and returns unpaired', async () => {
    const storage = new InMemoryExtensionStorage();
    await writePairedDevice(storage, {
      device_id: 'dev_revoked',
      account_id: 'acc_acme',
      credential: 'revoked_device_token',
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: '2026-12-12T00:00:00Z',
    });

    const fetchSpy = vi.fn<typeof fetch>(async () => {
      return new Response(JSON.stringify({ code: 'invalid_credentials' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const conn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
    });

    const result = await conn.listBots();
    expect(result.kind).toBe('unpaired');
    expect(result.bots).toEqual([]);
  });

  it('reports offline when browser has no connectivity in cloud mode', async () => {
    const storage = new InMemoryExtensionStorage();
    await writePairedDevice(storage, {
      device_id: 'dev_offline',
      account_id: 'acc_acme',
      credential: 'valid_token',
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: '2026-12-12T00:00:00Z',
    });

    const fetchSpy = vi.fn<typeof fetch>();
    const conn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      fetchFn: fetchSpy,
      isOnline: () => false,
    });

    const result = await conn.listBots();
    expect(result.kind).toBe('offline');
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('returns permissionRequired error without calling fetch when cloud origin host permission is missing', async () => {
    const storage = new InMemoryExtensionStorage();
    const logger = new MemoryExtensionLogger();
    const permissions = new MemoryOriginPermissionManager({
      initiallyGranted: [],
      allowRequests: false,
    });

    await writePairedDevice(storage, {
      device_id: 'dev_no_perm',
      account_id: 'acc_acme',
      credential: 'valid_token',
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: '2026-12-12T00:00:00Z',
    });

    const fetchSpy = vi.fn<typeof fetch>();
    const conn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      fetchFn: fetchSpy,
      logger,
    });

    const result = await conn.listBots();
    expect(result.kind).toBe('error');
    if (result.kind !== 'error') {
      throw new Error('expected error result');
    }
    expect(result.permissionRequired).toBe(true);
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(logger.entries.some((e) => e.outcome === 'permission_denied')).toBe(
      true,
    );
  });
});
