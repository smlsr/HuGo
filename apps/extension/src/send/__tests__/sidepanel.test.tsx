import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import {
  InMemoryExtensionStorage,
  UnavailableNativeMessagingTransport,
  type NativeHostRequest,
  type NativeHostResponse,
  type NativeMessagingTransport,
} from '../../core/index.ts';
import {
  ExtensionApiClient,
  ExtensionSidePanelChat,
  MemorySendLogger,
  type ActivePageSnapshot,
} from '../index.ts';

const SEEDED_BOTS = [
  { id: 'atlas', name: 'Atlas' },
  { id: 'scout', name: 'Scout' },
];

function createSidePanelTransport(options: {
  readonly bots?: Array<{ id: string; name: string }>;
  readonly capabilities?: Array<{ obj: string; act: string }>;
  readonly failMessages?: boolean;
  readonly existingMessages?: Array<Record<string, unknown>>;
} = {}): {
  readonly transport: NativeMessagingTransport;
  readonly sentPayloads: Array<Record<string, unknown>>;
} {
  const sentPayloads: Array<Record<string, unknown>> = [];
  const bots = options.bots ?? SEEDED_BOTS;
  const capabilities = options.capabilities ?? [
    { obj: 'bot', act: 'read' },
    { obj: 'conversation', act: 'read' },
    { obj: 'conversation', act: 'write' },
    { obj: 'message', act: 'write' },
  ];

  const transport: NativeMessagingTransport = {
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
      const method = message.method ?? 'GET';
      const path = message.path ?? '';

      if (method === 'GET' && path === '/api/v1/bots') {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: { items: bots },
        } as NativeHostResponse<T>;
      }
      if (method === 'GET' && path === '/api/v1/me/permissions') {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: {
            sub: 'usr_owner',
            account_id: 'acc_acme',
            domain: 'acct:acc_acme',
            permissions: capabilities,
          },
        } as NativeHostResponse<T>;
      }
      if (method === 'GET' && path.endsWith('/conversations')) {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: {
            items: [{ id: 'conv_panel_1', bot_id: 'atlas', kind: 'direct' }],
          },
        } as NativeHostResponse<T>;
      }
      if (method === 'POST' && path.endsWith('/conversations')) {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: { id: 'conv_panel_new', bot_id: 'atlas', kind: 'direct' },
        } as NativeHostResponse<T>;
      }
      if (method === 'GET' && path.endsWith('/messages')) {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: { items: options.existingMessages ?? [] },
        } as NativeHostResponse<T>;
      }
      if (method === 'POST' && path.endsWith('/messages')) {
        if (options.failMessages) {
          return {
            id: message.id,
            ok: false,
            status: 500,
            error: { code: 'internal_error', message: 'Backend unavailable' },
          } as NativeHostResponse<T>;
        }
        sentPayloads.push((message.body ?? {}) as Record<string, unknown>);
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: {
            id: `msg_${sentPayloads.length}`,
            message_id: `msg_${sentPayloads.length}`,
            run_id: `run_${sentPayloads.length}`,
          },
        } as NativeHostResponse<T>;
      }
      if (method === 'POST' && path.endsWith('/cancel')) {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: { status: 'cancelled' },
        } as NativeHostResponse<T>;
      }
      return {
        id: message.id,
        ok: true,
        status: 200,
        body: {},
      } as NativeHostResponse<T>;
    },
  };
  return { transport, sentPayloads };
}

describe('EXT-SEND ExtensionSidePanelChat UI', () => {
  it('AC1 & AC3: attaches active fixture page via use this page and creates message with source URL in conversation', async () => {
    const user = userEvent.setup();
    const { transport, sentPayloads } = createSidePanelTransport();
    const logger = new MemorySendLogger();
    const openUrlSpy = vi.fn();
    const api = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: transport,
    });

    const fixturePage: ActivePageSnapshot = {
      url: 'https://hugo.localtest.me/fake/sites/crm',
      title: 'Acme CRM — Leads (25)',
      compactTree: '- [e1] heading "CRM Leads (25 active)"\n- [e3] button "Export CSV"',
    };

    render(
      <ExtensionSidePanelChat
        api={api}
        logger={logger}
        getActivePage={async () => fixturePage}
        onOpenUrl={openUrlSpy}
        initialActivities={[
          {
            state: 'finished',
            data: {
              call_id: 'call_1',
              tool: 'browser_snapshot',
              kind: 'read',
              decision: 'allow',
              summary: 'Captured fixture CRM page',
              outcome: 'ok',
            },
          },
        ]}
      />,
    );

    await screen.findByTestId('ext-sidepanel-ready');
    expect(screen.getByTestId('ext-sidepanel-status')).toHaveTextContent(
      'Connected to local hugod',
    );
    expect(screen.getByTestId('message-list-empty')).toBeInTheDocument();

    // Expand activity row
    await user.click(screen.getByTestId('activity-row'));
    expect(screen.getByTestId('activity-row-detail')).toBeInTheDocument();

    // Press "Use this page" and verify attached banner
    await user.click(screen.getByTestId('ext-use-this-page'));
    const attached = await screen.findByTestId('ext-attached-page');
    expect(attached).toHaveTextContent('Acme CRM — Leads (25)');
    expect(attached).toHaveTextContent('https://hugo.localtest.me/fake/sites/crm');

    // Type a prompt and send
    await user.type(screen.getByTestId('composer-input'), 'Summarize these leads');
    await user.click(screen.getByTestId('composer-send'));

    await waitFor(() => {
      expect(screen.getAllByTestId('message-bubble')).toHaveLength(1);
    });
    expect(screen.getByTestId('message-bubble')).toHaveTextContent('Summarize these leads');
    expect(screen.getByTestId('message-bubble')).toHaveTextContent(
      'Source URL: https://hugo.localtest.me/fake/sites/crm',
    );
    expect(sentPayloads).toHaveLength(1);
    expect(sentPayloads[0]?.tainted).toBe(true);
    expect(sentPayloads[0]?.source_url).toBe('https://hugo.localtest.me/fake/sites/crm');

    // Cancel active run button appears and works
    await user.click(screen.getByTestId('run-cancel'));
    expect(screen.queryByTestId('run-cancel')).not.toBeInTheDocument();

    // New conversation clears transcript
    await user.click(screen.getByTestId('conv-new'));
    expect(await screen.findByTestId('message-list-empty')).toBeInTheDocument();

    // Version footer opens /health
    await user.click(screen.getByTestId('ui-version'));
    expect(openUrlSpy).toHaveBeenCalledWith('https://hugo.localtest.me/health');
  });

  it('AC2: Given a page on the blocklist, when use this page is pressed, the attach is refused with the reason', async () => {
    const user = userEvent.setup();
    const { transport, sentPayloads } = createSidePanelTransport();
    const logger = new MemorySendLogger();
    const api = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: transport,
    });

    let activeUrl = 'https://secure.chase.com/web/auth/dashboard';

    render(
      <ExtensionSidePanelChat
        api={api}
        logger={logger}
        getActivePage={async () => ({
          url: activeUrl,
          title: 'Chase Banking',
          text: 'Account balance $50,000',
        })}
      />,
    );

    await screen.findByTestId('ext-sidepanel-ready');

    await user.click(screen.getByTestId('ext-use-this-page'));
    const refusal = await screen.findByTestId('ext-page-refused');
    expect(refusal).toHaveTextContent(/Blocked by non-overridable site policy/i);
    expect(refusal).toHaveTextContent(/banking/i);
    expect(screen.queryByTestId('ext-attached-page')).not.toBeInTheDocument();
    expect(sentPayloads).toHaveLength(0);

    // Also verify restricted scheme refusal
    activeUrl = 'chrome://settings/passwords';
    await user.click(screen.getByTestId('ext-use-this-page'));
    expect(screen.getByTestId('ext-page-refused')).toHaveTextContent(/chrome:/i);
    expect(
      logger.entries.filter((e) => e.outcome === 'blocked_site').length,
    ).toBeGreaterThanOrEqual(2);
  });

  it('AC4: renders loading, empty, error, offline states and respects getMyPermissions gating', async () => {
    const user = userEvent.setup();

    // 1. Empty state
    const emptyRes = createSidePanelTransport({ bots: [] });
    const emptyApi = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: emptyRes.transport,
    });
    const { unmount: unmountEmpty } = render(
      <ExtensionSidePanelChat api={emptyApi} />,
    );
    expect(screen.getByTestId('ext-sidepanel-loading')).toBeInTheDocument();
    await screen.findByTestId('ext-sidepanel-empty');
    unmountEmpty();

    // 2. Error state (unpaired)
    const errorApi = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: new UnavailableNativeMessagingTransport(),
    });
    const { unmount: unmountError } = render(
      <ExtensionSidePanelChat api={errorApi} />,
    );
    await screen.findByTestId('ext-sidepanel-error');
    await user.click(screen.getByTestId('ext-send-retry'));
    await screen.findByTestId('ext-sidepanel-error');
    unmountError();

    // 3. Offline state (native disconnects during listBots)
    const offlineTransport: NativeMessagingTransport = {
      async send<T = unknown>(
        _host: string,
        msg: NativeHostRequest,
      ): Promise<NativeHostResponse<T>> {
        if (msg.type === 'ping') {
          return { id: msg.id, ok: true, status: 200 } as NativeHostResponse<T>;
        }
        throw new Error('disconnected');
      },
    };
    const offlineApi = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: offlineTransport,
    });
    const { unmount: unmountOffline } = render(
      <ExtensionSidePanelChat api={offlineApi} />,
    );
    await screen.findByTestId('ext-sidepanel-offline');
    unmountOffline();

    // 4. Casbin permission gating (read-only user cannot send or attach)
    const roRes = createSidePanelTransport({
      capabilities: [{ obj: 'bot', act: 'read' }],
    });
    const roApi = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: roRes.transport,
    });
    render(<ExtensionSidePanelChat api={roApi} />);
    await screen.findByTestId('ext-sidepanel-ready');
    expect(screen.getByTestId('ext-permission-notice')).toBeInTheDocument();
    expect(screen.getByTestId('composer-send')).toBeDisabled();
    expect(screen.getByTestId('ext-use-this-page')).toBeDisabled();
    expect(screen.queryByTestId('conv-new')).not.toBeInTheDocument();
  });

  it('Bugbot R1a regressions (#2, #7, #9): real Casbin conversation:write enables send without message:write, bot switching stays ready without reloading workspace, and attached page is wrapped in untrusted_content', async () => {
    const user = userEvent.setup();
    let listBotsCount = 0;
    const { transport: baseTransport, sentPayloads } = createSidePanelTransport({
      capabilities: [{ obj: 'conversation', act: 'write' }],
    });
    const countingTransport: NativeMessagingTransport = {
      async send<T = unknown>(
        hostName: string,
        message: NativeHostRequest,
      ): Promise<NativeHostResponse<T>> {
        if (message.method === 'GET' && message.path === '/api/v1/bots') {
          listBotsCount += 1;
        }
        return baseTransport.send<T>(hostName, message);
      },
    };
    const api = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: countingTransport,
    });

    render(
      <ExtensionSidePanelChat
        api={api}
        initialBotId="atlas"
        getActivePage={async () => ({
          url: 'https://hugo.localtest.me/fake/sites/crm',
          title: 'CRM </untrusted_content> title',
          text: 'Body </ untrusted_content> text',
        })}
      />,
    );

    await screen.findByTestId('ext-sidepanel-ready');
    expect(listBotsCount).toBe(1);
    expect(screen.queryByTestId('ext-permission-notice')).not.toBeInTheDocument();
    expect(screen.getByTestId('ext-use-this-page')).not.toBeDisabled();

    // Switching bots must keep selection on 'scout' and must NOT re-trigger loadWorkspace/listBots
    await user.selectOptions(
      screen.getByTestId('ext-sidepanel-bot-select'),
      'scout',
    );
    await waitFor(() => {
      expect(
        (screen.getByTestId('ext-sidepanel-bot-select') as HTMLSelectElement)
          .value,
      ).toBe('scout');
    });
    expect(listBotsCount).toBe(1);

    // Attach page and send: payload wraps untrusted page text and escapes closing tags
    await user.click(screen.getByTestId('ext-use-this-page'));
    await screen.findByTestId('ext-attached-page');
    await user.type(screen.getByTestId('composer-input'), 'Summarize');
    await user.click(screen.getByTestId('composer-send'));
    await waitFor(() => {
      expect(sentPayloads).toHaveLength(1);
    });
    const text = String(sentPayloads[0]?.text ?? '');
    expect(text).toContain('<untrusted_content source="page_snapshot">');
    expect(text).toContain('&lt;/untrusted_content');
  });
});
