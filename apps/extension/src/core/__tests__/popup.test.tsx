import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import {
  ExtensionConnection,
  ExtensionPairingClient,
  ExtensionPopup,
  InMemoryExtensionStorage,
  MemoryOriginPermissionManager,
  STORAGE_KEYS,
  UnavailableNativeMessagingTransport,
  clearPendingPairing,
  readPendingPairing,
  writePairedDevice,
  type NativeHostRequest,
  type NativeHostResponse,
  type NativeMessagingTransport,
  type OriginPermissionManager,
  type StorageChangeMap,
  type StorageChangedListener,
} from '../index.ts';

const SEEDED_BOTS = [
  { id: 'atlas', name: 'Atlas' },
  { id: 'scout', name: 'Scout' },
  { id: 'ledger', name: 'Ledger' },
  { id: 'relay', name: 'Relay' },
];

function createNativeTransport(
  bots: Array<{ id: string; name: string }>,
): NativeMessagingTransport {
  return {
    async send<T = unknown>(
      _hostName: string,
      message: NativeHostRequest,
    ): Promise<NativeHostResponse<T>> {
      if (message.type === 'ping') {
        return {
          id: message.id,
          ok: true,
          status: 200,
          version: '0.1.0.99.abcdef123',
        } as NativeHostResponse<T>;
      }
      return {
        id: message.id,
        ok: true,
        status: 200,
        body: { items: bots },
      } as NativeHostResponse<T>;
    },
  };
}

describe('EXT-SHELL ExtensionPopup UI', () => {
  it('AC1: popup connects by native messaging and lists seeded bots with clickable rows', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const openUrlSpy = vi.fn();

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: createNativeTransport(SEEDED_BOTS),
    });
    const pairing = new ExtensionPairingClient({ storage });

    render(
      <ExtensionPopup
        connection={connection}
        pairing={pairing}
        onOpenUrl={openUrlSpy}
        autoPoll={false}
      />,
    );

    const rows = await screen.findAllByTestId('roster-row');
    expect(rows).toHaveLength(4);
    expect(rows.map((r) => r.getAttribute('data-bot-id'))).toEqual([
      'atlas',
      'scout',
      'ledger',
      'relay',
    ]);
    expect(screen.getByTestId('ext-connection-mode')).toHaveTextContent(
      'Connected to local hugod',
    );

    // Click a roster row and verify visible selection result.
    await user.click(rows[0]!);
    expect(screen.getByTestId('ext-selected-bot')).toHaveTextContent('Atlas');

    // Click the version footer and verify it opens /health.
    const versionBtn = screen.getByTestId('ui-version');
    expect(versionBtn.textContent).toMatch(/^v\d+\.\d+\.\d+\.\d+\.[0-9a-zA-Z]+$/);
    await user.click(versionBtn);
    expect(openUrlSpy).toHaveBeenCalledWith('https://hugo.localtest.me/health');
  });

  it('AC2: popup shows pairing code flow and zero bot data when hugod and pairing are absent, then connects to cloud after pairing', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const permissions = new MemoryOriginPermissionManager();
    const openUrlSpy = vi.fn();

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_popup_test',
            user_code: 'PAIR-2026',
            verification_url: 'https://hugo.localtest.me/link?code=PAIR-2026',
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
            device_id: 'dev_popup_cloud',
            account_id: 'acc_acme',
            credential: 'cloud_device_jwt',
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/bots')) {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      permissions,
      fetchFn: fetchSpy,
    });

    render(
      <ExtensionPopup
        connection={connection}
        pairing={pairing}
        permissions={permissions}
        onOpenUrl={openUrlSpy}
        autoPoll={false}
      />,
    );

    await screen.findByTestId('ext-pairing-flow');
    expect(screen.queryAllByTestId('roster-row')).toHaveLength(0);
    expect(screen.getByTestId('ext-connection-mode')).toHaveTextContent(
      'Pairing required',
    );

    await user.click(screen.getByTestId('ext-pair-start'));
    expect(permissions.requestedOrigins).toEqual(['https://hugo.localtest.me/*']);
    expect(await screen.findByTestId('ext-pair-code')).toHaveTextContent(
      'PAIR-2026',
    );

    await user.click(screen.getByTestId('ext-pair-open-link'));
    expect(openUrlSpy).toHaveBeenCalledWith(
      'https://hugo.localtest.me/link?code=PAIR-2026',
    );

    await user.click(screen.getByTestId('ext-pair-poll'));

    const rows = await screen.findAllByTestId('roster-row');
    expect(rows.map((r) => r.getAttribute('data-bot-id'))).toEqual([
      'atlas',
      'scout',
      'ledger',
      'relay',
    ]);
    expect(screen.getByTestId('ext-connection-mode')).toHaveTextContent(
      'Connected to HuGo Cloud',
    );

    // Unpairing returns cleanly to the pairing flow with zero bot rows.
    await user.click(screen.getByTestId('ext-unpair'));
    await screen.findByTestId('ext-pairing-flow');
    expect(screen.queryAllByTestId('roster-row')).toHaveLength(0);
  });

  it('resumes persisted pairing session after popup closes to open /link and completes pairing on reopen', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const permissions = new MemoryOriginPermissionManager();
    let approved = false;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_reopen_test',
            user_code: 'OPEN-4321',
            verification_url: 'https://hugo.localtest.me/link?code=OPEN-4321',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        if (!approved) {
          return new Response(
            JSON.stringify({ status: 'pending', interval_seconds: 5 }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          );
        }
        return new Response(
          JSON.stringify({
            status: 'linked',
            device_id: 'dev_reopen',
            account_id: 'acc_acme',
            credential: 'reopen_jwt',
            token_type: 'Bearer',
            expires_at: '2099-01-01T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/bots')) {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('not found', { status: 404 });
    });

    const openPopup = () => {
      const connection = new ExtensionConnection({
        storage,
        nativeTransport: new UnavailableNativeMessagingTransport(),
        permissions,
        fetchFn: fetchSpy,
      });
      const pairing = new ExtensionPairingClient({
        storage,
        sessionStorage,
        permissions,
        fetchFn: fetchSpy,
      });
      return render(
        <ExtensionPopup
          connection={connection}
          pairing={pairing}
          permissions={permissions}
          onOpenUrl={vi.fn()}
          autoPoll={false}
        />,
      );
    };

    // First popup open: start pairing, then unmount (simulating popup closing when /link tab opens).
    const first = openPopup();
    await screen.findByTestId('ext-pairing-flow');
    await user.click(screen.getByTestId('ext-pair-start'));
    expect(await screen.findByTestId('ext-pair-code')).toHaveTextContent(
      'OPEN-4321',
    );
    expect(await readPendingPairing(sessionStorage)).toBeDefined();
    first.unmount();

    // User reopens popup before approval: code is still shown with Cancel option.
    const second = openPopup();
    expect(await screen.findByTestId('ext-pair-code')).toHaveTextContent(
      'OPEN-4321',
    );
    second.unmount();

    // User approves /link in tab, then reopens popup: pairing completes automatically and wipes session key.
    approved = true;
    const third = openPopup();
    const rows = await screen.findAllByTestId('roster-row');
    expect(rows.map((r) => r.getAttribute('data-bot-id'))).toEqual([
      'atlas',
      'scout',
      'ledger',
      'relay',
    ]);
    expect(await readPendingPairing(sessionStorage)).toBeUndefined();
    third.unmount();
  });

  it('shows ext-unpair during cloud offline and error states and supports granting revoked host permission', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const permissions = new MemoryOriginPermissionManager({
      initiallyGranted: ['https://hugo.localtest.me'],
      allowRequests: true,
    });

    const seedPairing = async () => {
      await writePairedDevice(storage, {
        device_id: 'dev_cloud_err',
        account_id: 'acc_acme',
        credential: 'tok',
        token_type: 'Bearer',
        expires_at: '2099-01-01T00:00:00Z',
        cloud_base_url: 'https://hugo.localtest.me',
        linked_at: '2026-12-12T00:00:00Z',
      });
    };

    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      permissions,
    });

    // Offline cloud state must render ext-unpair and let user return to pairing flow.
    await seedPairing();
    const offlineConn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      isOnline: () => false,
    });
    const offView = render(
      <ExtensionPopup
        connection={offlineConn}
        pairing={pairing}
        permissions={permissions}
        autoPoll={false}
      />,
    );
    await screen.findByTestId('ext-state-offline');
    expect(screen.getByTestId('ext-unpair')).toBeInTheDocument();
    await user.click(screen.getByTestId('ext-unpair'));
    await screen.findByTestId('ext-pairing-flow');
    offView.unmount();

    // Error state (HTTP 503) in cloud mode must also render ext-unpair.
    await seedPairing();
    const errorConn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      fetchFn: vi.fn<typeof fetch>(async () => {
        return new Response(JSON.stringify({ message: 'down' }), {
          status: 503,
          headers: { 'Content-Type': 'application/json' },
        });
      }),
    });
    const errView = render(
      <ExtensionPopup
        connection={errorConn}
        pairing={pairing}
        permissions={permissions}
        autoPoll={false}
      />,
    );
    await screen.findByTestId('ext-state-error');
    expect(screen.getByTestId('ext-unpair')).toBeInTheDocument();
    await user.click(screen.getByTestId('ext-unpair'));
    await screen.findByTestId('ext-pairing-flow');
    errView.unmount();

    // Revoked host permission in cloud mode renders BOTH ext-grant-permission and ext-unpair, and granting recovers.
    await seedPairing();
    permissions.revoke('https://hugo.localtest.me');
    const permConn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      fetchFn: vi.fn<typeof fetch>(async () => {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }),
    });
    render(
      <ExtensionPopup
        connection={permConn}
        pairing={pairing}
        permissions={permissions}
        autoPoll={false}
      />,
    );
    await screen.findByTestId('ext-state-error');
    expect(screen.getByTestId('ext-unpair')).toBeInTheDocument();
    await user.click(screen.getByTestId('ext-grant-permission'));
    const rows = await screen.findAllByTestId('roster-row');
    expect(rows).toHaveLength(4);
  });

  it('AC3: popup covers empty, offline, error, loading, and ready states with atlas, scout, ledger, relay', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const permissions = new MemoryOriginPermissionManager({
      initiallyGranted: ['https://hugo.localtest.me'],
    });

    // Empty state via native messaging.
    const emptyConn = new ExtensionConnection({
      storage,
      nativeTransport: createNativeTransport([]),
    });
    const pairing = new ExtensionPairingClient({ storage, permissions });

    const { unmount } = render(
      <ExtensionPopup
        connection={emptyConn}
        pairing={pairing}
        permissions={permissions}
        autoPoll={false}
      />,
    );
    await screen.findByTestId('ext-state-empty');
    unmount();

    // Offline state via paired cloud mode when browser is offline.
    await writePairedDevice(storage, {
      device_id: 'dev_off',
      account_id: 'acc_acme',
      credential: 'tok',
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: '2026-12-12T00:00:00Z',
    });
    const offlineConn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      isOnline: () => false,
    });
    const offRender = render(
      <ExtensionPopup
        connection={offlineConn}
        pairing={pairing}
        permissions={permissions}
        autoPoll={false}
      />,
    );
    await screen.findByTestId('ext-state-offline');
    expect(screen.getByTestId('ext-connection-mode')).toHaveTextContent('Offline');
    offRender.unmount();

    // Error state then refresh recovery to ready with all 4 seeded bots.
    let failFirst = true;
    const errorThenReadyConn = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      fetchFn: vi.fn<typeof fetch>(async () => {
        if (failFirst) {
          failFirst = false;
          return new Response(JSON.stringify({ message: 'boom' }), {
            status: 503,
            headers: { 'Content-Type': 'application/json' },
          });
        }
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }),
    });

    render(
      <ExtensionPopup
        connection={errorThenReadyConn}
        pairing={pairing}
        permissions={permissions}
        autoPoll={false}
      />,
    );

    await screen.findByTestId('ext-state-error');
    expect(screen.getByTestId('ext-connection-mode')).toHaveTextContent('Error');

    await user.click(screen.getByTestId('ext-refresh'));
    await waitFor(() => {
      expect(screen.getAllByTestId('roster-row')).toHaveLength(4);
    });
    expect(screen.getByTestId('ext-state-ready')).toBeInTheDocument();
  });

  it('delegates timer polling to background when runtime messaging exists and updates via storage.onChanged without 401 race', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const permissions = new MemoryOriginPermissionManager();
    const storageListeners = new Set<StorageChangedListener>();
    const emitStorageChange = (changes: StorageChangeMap, areaName: string) => {
      for (const listener of storageListeners) {
        listener(changes, areaName);
      }
    };
    const sendMessageSpy = vi.fn(() => Promise.resolve({ ok: true }));
    let pollRequestsFromPopup = 0;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_bg_owned',
            user_code: 'SYNC-5555',
            verification_url: 'https://hugo.localtest.me/link?code=SYNC-5555',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 2,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        pollRequestsFromPopup += 1;
        // Single-use device_code was already consumed by background.
        return new Response(JSON.stringify({ code: 'invalid_credentials' }), {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (req.url.endsWith('/api/v1/bots')) {
        return new Response(JSON.stringify({ items: SEEDED_BOTS }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('not found', { status: 404 });
    });

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      permissions,
      fetchFn: fetchSpy,
    });

    render(
      <ExtensionPopup
        connection={connection}
        pairing={pairing}
        permissions={permissions}
        autoPoll={true}
        storageEvents={{
          addListener: (fn) => storageListeners.add(fn),
          removeListener: (fn) => storageListeners.delete(fn),
        }}
        runtimeMessaging={{ sendMessage: sendMessageSpy }}
      />,
    );

    await screen.findByTestId('ext-pairing-flow');
    await user.click(screen.getByTestId('ext-pair-start'));
    expect(await screen.findByTestId('ext-pair-code')).toHaveTextContent(
      'SYNC-5555',
    );
    expect(sendMessageSpy).toHaveBeenCalledWith({ type: 'hugo.ext.pair_poll' });
    expect(pollRequestsFromPopup).toBe(0);

    // Background worker finishes pairing and writes pairedDevice + clears pendingPairing.
    const pairedRecord = {
      device_id: 'dev_bg_synced',
      account_id: 'acc_acme',
      credential: 'synced_jwt',
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: new Date().toISOString(),
    };
    await clearPendingPairing(sessionStorage);
    await writePairedDevice(storage, pairedRecord);
    emitStorageChange(
      { [STORAGE_KEYS.pairedDevice]: { newValue: pairedRecord } },
      'local',
    );

    const rows = await screen.findAllByTestId('roster-row');
    expect(rows).toHaveLength(4);
    expect(screen.getByTestId('ext-connection-mode')).toHaveTextContent(
      'Connected to HuGo Cloud',
    );
    expect(pollRequestsFromPopup).toBe(0);
  });

  it('delegates manual ext-pair-poll click to background messaging and surfaces background expired/refused/offline outcomes via storage.onChanged', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();
    const permissions = new MemoryOriginPermissionManager();
    const storageListeners = new Set<StorageChangedListener>();
    const emitStorageChange = (changes: StorageChangeMap, areaName: string) => {
      for (const listener of storageListeners) {
        listener(changes, areaName);
      }
    };
    let directPopupPollCount = 0;

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const req = input instanceof Request ? input : new Request(input, init);
      if (req.url.endsWith('/api/v1/devices/link/start')) {
        return new Response(
          JSON.stringify({
            device_code: 'dlink_bg_outcome',
            user_code: 'OUTC-4444',
            verification_url: 'https://hugo.localtest.me/link?code=OUTC-4444',
            expires_at: '2099-01-01T00:10:00Z',
            expires_in: 600,
            interval_seconds: 5,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (req.url.endsWith('/api/v1/devices/link/poll')) {
        directPopupPollCount += 1;
        return new Response(JSON.stringify({ status: 'pending' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('not found', { status: 404 });
    });

    const sendMessageSpy = vi.fn(async () => ({
      ok: true,
      result: {
        kind: 'outcome' as const,
        deviceCode: 'dlink_bg_outcome',
        outcome: {
          kind: 'offline' as const,
          message: 'HuGo Cloud is unreachable. Check your connection and retry.',
        },
      },
    }));

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions,
      fetchFn: fetchSpy,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      permissions,
      fetchFn: fetchSpy,
    });

    render(
      <ExtensionPopup
        connection={connection}
        pairing={pairing}
        permissions={permissions}
        autoPoll={false}
        storageEvents={{
          addListener: (fn) => storageListeners.add(fn),
          removeListener: (fn) => storageListeners.delete(fn),
        }}
        runtimeMessaging={{ sendMessage: sendMessageSpy }}
      />,
    );

    await screen.findByTestId('ext-pairing-flow');
    await user.click(screen.getByTestId('ext-pair-start'));
    expect(await screen.findByTestId('ext-pair-code')).toHaveTextContent(
      'OUTC-4444',
    );

    // Manual "Check status" click must delegate via runtime messaging (zero direct popup HTTP polls)
    // and surface the returned offline outcome cleanly.
    await user.click(screen.getByTestId('ext-pair-poll'));
    expect(sendMessageSpy).toHaveBeenCalledWith({ type: 'hugo.ext.pair_poll' });
    expect(directPopupPollCount).toBe(0);
    expect(
      await screen.findByText(
        'HuGo Cloud is unreachable. Check your connection and retry.',
      ),
    ).toBeInTheDocument();

    // Background later sees 410 expired, clears pendingPairing, and writes lastPairingOutcome:
    // popup must clear the active code card and display the expired message instead of staying stuck.
    emitStorageChange(
      {
        [STORAGE_KEYS.pendingPairing]: {
          oldValue: { start: { device_code: 'dlink_bg_outcome' } },
          newValue: undefined,
        },
      },
      'session',
    );
    emitStorageChange(
      {
        [STORAGE_KEYS.lastPairingOutcome]: {
          newValue: {
            device_code: 'dlink_bg_outcome',
            status: 'expired',
            message: 'Pairing code expired. Request a new code to continue.',
            at: new Date().toISOString(),
          },
        },
      },
      'session',
    );

    await waitFor(() => {
      expect(screen.queryByTestId('ext-pair-code')).not.toBeInTheDocument();
    });
    expect(
      screen.getByText('Pairing code expired. Request a new code to continue.'),
    ).toBeInTheDocument();
    expect(directPopupPollCount).toBe(0);
  });

  it('handles requestOriginPermission rejection cleanly in UI error state without unhandled rejection', async () => {
    const user = userEvent.setup();
    const storage = new InMemoryExtensionStorage();
    const sessionStorage = new InMemoryExtensionStorage();

    await writePairedDevice(storage, {
      device_id: 'dev_perm_reject',
      account_id: 'acc_acme',
      credential: 'tok',
      token_type: 'Bearer',
      expires_at: '2099-01-01T00:00:00Z',
      cloud_base_url: 'https://hugo.localtest.me',
      linked_at: '2026-12-12T00:00:00Z',
    });

    const failingPermissions: OriginPermissionManager = {
      async hasOriginPermission() {
        return false;
      },
      async requestOriginPermission() {
        throw new Error('Permissions API rejected request');
      },
    };

    const connection = new ExtensionConnection({
      storage,
      nativeTransport: new UnavailableNativeMessagingTransport(),
      permissions: failingPermissions,
    });
    const pairing = new ExtensionPairingClient({
      storage,
      sessionStorage,
      permissions: failingPermissions,
    });

    render(
      <ExtensionPopup
        connection={connection}
        pairing={pairing}
        permissions={failingPermissions}
        autoPoll={false}
      />,
    );

    await screen.findByTestId('ext-state-error');
    await user.click(screen.getByTestId('ext-grant-permission'));

    await waitFor(() => {
      expect(screen.getByTestId('ext-state-error')).toHaveTextContent(
        'Permissions API rejected request',
      );
    });
    expect(screen.getByTestId('ext-grant-permission')).toBeInTheDocument();
  });

  it('keeps default chrome.runtime.sendMessage reference stable across renders without re-triggering loadBots', async () => {
    const storage = new InMemoryExtensionStorage();
    const listBotsSpy = vi.fn(async () => ({
      kind: 'ok' as const,
      connection: {
        mode: 'native' as const,
        label: 'Connected to local hugod',
      },
      bots: SEEDED_BOTS,
    }));
    const sendMessageSpy = vi.fn(() => Promise.resolve({ ok: true }));
    const storageAddListener = vi.fn();
    const storageRemoveListener = vi.fn();
    const originalChrome = (globalThis as { chrome?: unknown }).chrome;
    (globalThis as { chrome?: unknown }).chrome = {
      runtime: { sendMessage: sendMessageSpy },
      storage: {
        onChanged: {
          addListener: storageAddListener,
          removeListener: storageRemoveListener,
        },
      },
    };
    try {
      const connection = {
        listBots: listBotsSpy,
      } as unknown as ExtensionConnection;
      const pairing = new ExtensionPairingClient({ storage });
      const { unmount } = render(
        <ExtensionPopup connection={connection} pairing={pairing} />,
      );
      expect(await screen.findAllByTestId('roster-row')).toHaveLength(4);
      expect(listBotsSpy).toHaveBeenCalledTimes(1);
      expect(storageAddListener).toHaveBeenCalledTimes(1);
      unmount();
      expect(storageRemoveListener).toHaveBeenCalledTimes(1);
    } finally {
      if (originalChrome === undefined) {
        delete (globalThis as { chrome?: unknown }).chrome;
      } else {
        (globalThis as { chrome?: unknown }).chrome = originalChrome;
      }
    }
  });
});
