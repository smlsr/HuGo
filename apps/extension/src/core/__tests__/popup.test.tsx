import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import {
  ExtensionConnection,
  ExtensionPairingClient,
  ExtensionPopup,
  InMemoryExtensionStorage,
  MemoryOriginPermissionManager,
  UnavailableNativeMessagingTransport,
  readPendingPairing,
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
});
