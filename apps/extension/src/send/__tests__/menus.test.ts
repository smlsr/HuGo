import { describe, expect, it, vi } from 'vitest';
import {
  InMemoryExtensionStorage,
  type NativeHostRequest,
  type NativeHostResponse,
  type NativeMessagingTransport,
} from '../../core/index.ts';
import {
  CONTEXT_MENU_BOT_PREFIX,
  CONTEXT_MENU_ROOT_ID,
  CONTEXT_MENU_SCREENSHOT_PREFIX,
  ExtensionApiClient,
  MemorySendLogger,
  buildContextMenuSpecs,
  evaluateSiteBlocklist,
  handleContextMenuSend,
  registerSendContextMenus,
  sendToBot,
  type ChromeContextMenusLike,
} from '../index.ts';

const SEEDED_BOTS = [
  { id: 'atlas', name: 'Atlas' },
  { id: 'scout', name: 'Scout' },
];

interface RecordedApiCall {
  readonly method: string;
  readonly path: string;
  readonly headers?: Record<string, string>;
  readonly body?: unknown;
}

function createFakeNativeTransport(): {
  readonly transport: NativeMessagingTransport;
  readonly calls: RecordedApiCall[];
} {
  const calls: RecordedApiCall[] = [];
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
      calls.push({
        method,
        path,
        headers: message.headers,
        body: message.body,
      });

      if (method === 'POST' && path.endsWith('/conversations')) {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: {
            id: 'conv_atlas_send_01',
            bot_id: 'atlas',
            kind: 'direct',
            title: 'Browser send',
          },
        } as NativeHostResponse<T>;
      }
      if (method === 'POST' && path.endsWith('/messages')) {
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: {
            id: 'msg_ext_send_01',
            message_id: 'msg_ext_send_01',
            run_id: 'run_ext_send_01',
          },
        } as NativeHostResponse<T>;
      }
      if (method === 'POST' && path === '/api/v1/blobs/uploads') {
        const reqBody = (message.body ?? {}) as { sha256?: string };
        return {
          id: message.id,
          ok: true,
          status: 200,
          body: {
            sha256: reqBody.sha256 ?? 'deadbeef',
            exists: true,
          },
        } as NativeHostResponse<T>;
      }
      return {
        id: message.id,
        ok: true,
        status: 200,
        body: { items: SEEDED_BOTS },
      } as NativeHostResponse<T>;
    },
  };
  return { transport, calls };
}

describe('EXT-SEND context menus and sendToBot', () => {
  it('AC1: Given a selection on a page, when Send to atlas is chosen, a message with selection and source URL is created', async () => {
    const { transport, calls } = createFakeNativeTransport();
    const logger = new MemorySendLogger();
    const api = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: transport,
    });

    const createdMenus: Array<{ id: string; title: string }> = [];
    const menusApi: ChromeContextMenusLike = {
      removeAll(cb) {
        cb?.();
      },
      create(props) {
        createdMenus.push({ id: props.id, title: props.title });
      },
    };
    await registerSendContextMenus(menusApi, SEEDED_BOTS);
    expect(createdMenus.some((m) => m.id === CONTEXT_MENU_ROOT_ID)).toBe(true);
    expect(
      createdMenus.some(
        (m) =>
          m.id === `${CONTEXT_MENU_BOT_PREFIX}atlas` &&
          m.title === 'Send to Atlas',
      ),
    ).toBe(true);

    const res = await handleContextMenuSend(
      {
        menuItemId: `${CONTEXT_MENU_BOT_PREFIX}atlas`,
        selectionText: 'Lead 01 — Globex Manufacturing — Qualified',
        pageUrl: 'https://hugo.localtest.me/fake/sites/crm?token=secret123',
      },
      {
        id: 42,
        windowId: 1,
        url: 'https://hugo.localtest.me/fake/sites/crm?token=secret123',
        title: 'Acme CRM — Leads',
      },
      { api, logger },
    );

    expect(res).toBeDefined();
    expect(res?.ok).toBe(true);
    if (!res || !res.ok) return;

    expect(res.sendKind).toBe('selection');
    expect(res.botId).toBe('atlas');
    expect(res.conversationId).toBe('conv_atlas_send_01');
    expect(res.messageId).toBe('msg_ext_send_01');
    expect(res.runId).toBe('run_ext_send_01');
    // Sensitive query param stripped from source URL
    expect(res.sourceUrl).toContain('https://hugo.localtest.me/fake/sites/crm');
    expect(res.sourceUrl).not.toContain('secret123');

    const msgCall = calls.find((c) => c.path.endsWith('/messages'));
    expect(msgCall).toBeDefined();
    expect(msgCall?.headers?.['Idempotency-Key']).toBeTruthy();
    const payload = msgCall?.body as {
      text: string;
      source_url: string;
      tainted: boolean;
      attachments: Array<{ kind: string; text_excerpt?: string; tainted: boolean }>;
    };
    expect(payload.text).toContain('Lead 01 — Globex Manufacturing — Qualified');
    expect(payload.text).toContain('Source URL: https://hugo.localtest.me/fake/sites/crm');
    expect(payload.tainted).toBe(true);
    expect(payload.attachments[0]?.kind).toBe('selection');
    expect(payload.attachments[0]?.tainted).toBe(true);

    // Structured ext.ext_send log emitted without message content or secrets
    const log = logger.entries.find((e) => e.event === 'ext.ext_send');
    expect(log).toMatchObject({
      event: 'ext.ext_send',
      outcome: 'ok',
      bot_id: 'atlas',
      run_id: 'run_ext_send_01',
      send_kind: 'selection',
    });
    expect(JSON.stringify(log)).not.toContain('Globex Manufacturing');
    expect(JSON.stringify(log)).not.toContain('secret123');
  });

  it('AC4: supports all five send kinds (page, selection, link, image, screenshot) with attachments and Idempotency-Key', async () => {
    const { transport, calls } = createFakeNativeTransport();
    const logger = new MemorySendLogger();
    const api = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: transport,
    });

    // 1. page
    const pageRes = await sendToBot(
      api,
      {
        kind: 'page',
        botId: 'atlas',
        sourceUrl: 'https://hugo.localtest.me/fake/sites/crm',
        pageTitle: 'Acme CRM',
        pageText: 'CRM Leads (25 active)',
      },
      logger,
    );
    expect(pageRes.ok).toBe(true);
    if (pageRes.ok) {
      expect(pageRes.attachments[0]?.kind).toBe('page_snapshot');
      expect(pageRes.attachments[0]?.text_excerpt).toContain('CRM Leads');
    }

    // 2. selection
    const selRes = await sendToBot(
      api,
      {
        kind: 'selection',
        botId: 'atlas',
        sourceUrl: 'https://hugo.localtest.me/fake/sites/crm',
        selectionText: 'Initech Labs',
      },
      logger,
    );
    expect(selRes.ok).toBe(true);
    if (selRes.ok) {
      expect(selRes.attachments[0]?.kind).toBe('selection');
    }

    // 3. link
    const linkRes = await sendToBot(
      api,
      {
        kind: 'link',
        botId: 'atlas',
        sourceUrl: 'https://hugo.localtest.me/fake/sites/crm',
        linkUrl: 'https://hugo.localtest.me/fake/sites/shop',
        linkText: 'Supply Shop',
      },
      logger,
    );
    expect(linkRes.ok).toBe(true);
    if (linkRes.ok) {
      expect(linkRes.attachments[0]?.kind).toBe('link');
      expect(linkRes.attachments[0]?.url).toBe('https://hugo.localtest.me/fake/sites/shop');
    }

    // 4. image
    const imgRes = await sendToBot(
      api,
      {
        kind: 'image',
        botId: 'atlas',
        sourceUrl: 'https://hugo.localtest.me/fake/sites/shop',
        imageUrl: 'https://hugo.localtest.me/fake/sites/shop/sensor.png',
        imageAlt: 'Sensor Kit Pro',
      },
      logger,
    );
    expect(imgRes.ok).toBe(true);
    if (imgRes.ok) {
      expect(imgRes.attachments[0]?.kind).toBe('image');
      expect(imgRes.blocks.some((b) => b.kind === 'image')).toBe(true);
    }

    // 5. screenshot via context menu
    const captureVisibleTab = vi.fn(
      async () => 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB',
    );
    const shotRes = await handleContextMenuSend(
      {
        menuItemId: `${CONTEXT_MENU_SCREENSHOT_PREFIX}atlas`,
        pageUrl: 'https://hugo.localtest.me/fake/sites/crm',
      },
      {
        id: 7,
        windowId: 3,
        url: 'https://hugo.localtest.me/fake/sites/crm',
        title: 'Acme CRM',
      },
      { api, logger, screenshotCapture: { captureVisibleTab } },
    );
    expect(captureVisibleTab).toHaveBeenCalledWith(3, { format: 'png' });
    expect(shotRes?.ok).toBe(true);
    if (shotRes?.ok) {
      expect(shotRes.sendKind).toBe('screenshot');
      expect(shotRes.attachments[0]?.kind).toBe('screenshot');
      expect(shotRes.blocks.some((b) => b.kind === 'image')).toBe(true);
    }
    expect(calls.some((c) => c.path === '/api/v1/blobs/uploads')).toBe(true);
    expect(buildContextMenuSpecs(SEEDED_BOTS).length).toBe(5);
  });

  it('AC2: refuses sends from non-overridable blocklisted sites (banking, password managers, health portals, restricted schemes)', async () => {
    const { transport, calls } = createFakeNativeTransport();
    const logger = new MemorySendLogger();
    const api = new ExtensionApiClient({
      storage: new InMemoryExtensionStorage(),
      nativeTransport: transport,
    });

    const blockedUrls = [
      'https://secure.chase.com/web/auth/dashboard',
      'https://my.1password.com/vaults',
      'https://patient.mychart.org/MyChart/',
      'chrome://settings/passwords',
      'file:///etc/passwd',
      'http://169.254.169.254/latest/meta-data/',
    ];

    for (const url of blockedUrls) {
      const check = evaluateSiteBlocklist(url);
      expect(check.blocked).toBe(true);

      const res = await sendToBot(
        api,
        {
          kind: 'selection',
          botId: 'atlas',
          sourceUrl: url,
          selectionText: 'sensitive text',
        },
        logger,
      );
      expect(res.ok).toBe(false);
      if (!res.ok) {
        expect(res.kind).toBe('blocked');
        expect(res.reason).toMatch(/Blocked/i);
      }
    }

    // Zero API requests dispatched for blocked sites
    expect(calls).toHaveLength(0);
    expect(logger.entries.every((e) => e.outcome === 'blocked_site')).toBe(true);
  });
});
