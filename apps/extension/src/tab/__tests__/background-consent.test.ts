import { afterEach, describe, expect, it, vi } from 'vitest';
import { STORAGE_KEYS } from '../../core/storage.ts';
import { TAB_CONSENT_STORAGE_KEY, type TabConsentGrant } from '../index.ts';

type StorageChangedFn = (
  changes: Record<string, { oldValue?: unknown; newValue?: unknown }>,
  areaName: string,
) => void;

type RuntimeMessageFn = (
  message: unknown,
  sender:
    | {
        id?: string;
        url?: string;
        tab?: { id?: number; url?: string };
      }
    | undefined,
  sendResponse: (response: unknown) => void,
) => boolean | void;

async function bootBackgroundWithMockChrome(options: {
  readonly sendNativeMessage?: (
    hostName: string,
    message: Record<string, unknown>,
  ) => Promise<Record<string, unknown>>;
  readonly initialSessionData?: Record<string, unknown>;
  readonly initialLocalData?: Record<string, unknown>;
}) {
  const localData: Record<string, unknown> = { ...(options.initialLocalData ?? {}) };
  const sessionData: Record<string, unknown> = { ...(options.initialSessionData ?? {}) };

  const storageListeners: StorageChangedFn[] = [];
  const runtimeListeners: RuntimeMessageFn[] = [];
  const sentTabMessages: Array<{ tabId: number; message: unknown }> = [];
  const activeMenuIds = new Set<string>();
  const duplicateMenuIds: string[] = [];
  const menuSnapshots: Array<string[]> = [];

  const mockChrome = {
    contextMenus: {
      removeAll(cb?: () => void) {
        activeMenuIds.clear();
        cb?.();
      },
      create(props: { id: string }) {
        if (activeMenuIds.has(props.id)) {
          duplicateMenuIds.push(props.id);
        }
        activeMenuIds.add(props.id);
        menuSnapshots.push(Array.from(activeMenuIds));
      },
      onClicked: {
        addListener: vi.fn(),
      },
    },
    tabs: {
      sendMessage: vi.fn(async (tabId: number, message: unknown) => {
        sentTabMessages.push({ tabId, message });
      }),
    },
    storage: {
      local: {
        get: vi.fn(async (keys: string | string[]) => {
          const list = Array.isArray(keys) ? keys : [keys];
          const out: Record<string, unknown> = {};
          for (const k of list) {
            if (k in localData) out[k] = localData[k];
          }
          return out;
        }),
        set: vi.fn(async (items: Record<string, unknown>) => {
          Object.assign(localData, items);
        }),
        remove: vi.fn(async (keys: string | string[]) => {
          for (const k of Array.isArray(keys) ? keys : [keys]) {
            delete localData[k];
          }
        }),
      },
      session: {
        get: vi.fn(async (keys: string | string[]) => {
          const list = Array.isArray(keys) ? keys : [keys];
          const out: Record<string, unknown> = {};
          for (const k of list) {
            if (k in sessionData) out[k] = sessionData[k];
          }
          return out;
        }),
        set: vi.fn(async (items: Record<string, unknown>) => {
          Object.assign(sessionData, items);
        }),
        remove: vi.fn(async (keys: string | string[]) => {
          for (const k of Array.isArray(keys) ? keys : [keys]) {
            delete sessionData[k];
          }
        }),
      },
      onChanged: {
        addListener(fn: StorageChangedFn) {
          storageListeners.push(fn);
        },
      },
    },
    permissions: {
      contains: vi.fn(async () => true),
      request: vi.fn(async () => true),
    },
    runtime: {
      id: 'ext-hugo-test',
      getURL: (path: string) =>
        `chrome-extension://ext-hugo-test/${path.replace(/^\/+/, '')}`,
      lastError: undefined as undefined | { message: string },
      sendNativeMessage: vi.fn(
        (
          hostName: string,
          message: Record<string, unknown>,
          callback: (response: unknown) => void,
        ) => {
          if (!options.sendNativeMessage) {
            callback({
              id: message.id,
              ok: true,
              status: 200,
              body: { items: [] },
            });
            return;
          }
          void options.sendNativeMessage(hostName, message).then((res) => {
            callback(res);
          });
        },
      ),
      onMessage: {
        addListener(fn: RuntimeMessageFn) {
          runtimeListeners.push(fn);
        },
      },
    },
  };

  (globalThis as Record<string, unknown>).chrome = mockChrome;
  (globalThis as Record<string, unknown>).defineBackground = (fn: () => void) => fn;

  vi.resetModules();
  const mod = await import('../../../entrypoints/background.ts');
  const init = mod.default as unknown as () => void;
  init();

  const dispatchRuntimeMessage = (
    message: unknown,
    sender?: { id?: string; url?: string; tab?: { id?: number; url?: string } },
  ): Promise<unknown> =>
    dispatchRuntimeMessageDetailed(message, sender).then((r) => r.response);

  const dispatchRuntimeMessageDetailed = (
    message: unknown,
    sender?: { id?: string; url?: string; tab?: { id?: number; url?: string } },
  ): Promise<{
    response: unknown;
    responseCount: number;
    returnValues: Array<boolean | void>;
  }> =>
    new Promise((resolve) => {
      let responded = false;
      let firstResponse: unknown = undefined;
      let responseCount = 0;
      const returnValues: Array<boolean | void> = [];
      let settled = false;
      const finish = () => {
        if (!settled) {
          settled = true;
          resolve({
            response: firstResponse,
            responseCount,
            returnValues,
          });
        }
      };
      const sendResponse = (res: unknown) => {
        responseCount += 1;
        if (!responded) {
          responded = true;
          firstResponse = res;
          queueMicrotask(finish);
        }
      };
      // Real Chrome invokes every registered onMessage listener regardless of earlier return values.
      for (const listener of runtimeListeners) {
        returnValues.push(listener(message, sender, sendResponse));
      }
      if (!responded) {
        setTimeout(finish, 50);
      }
    });

  const emitStorageChange = (
    changes: Record<string, { oldValue?: unknown; newValue?: unknown }>,
    areaName: string,
  ) => {
    for (const listener of storageListeners) {
      listener(changes, areaName);
    }
  };

  return {
    activeMenuIds,
    duplicateMenuIds,
    sentTabMessages,
    dispatchRuntimeMessage,
    dispatchRuntimeMessageDetailed,
    emitStorageChange,
  };
}

describe('Bugbot R2 background entrypoint regressions (#1, #2, #6)', () => {
  afterEach(() => {
    delete (globalThis as Record<string, unknown>).chrome;
    delete (globalThis as Record<string, unknown>).defineBackground;
    vi.restoreAllMocks();
  });

  it('Finding #1: check_consent evaluates destination req.url when sender.tab is present and checks site blocklist before invalid_consent_check_request', async () => {
    const grant: TabConsentGrant = {
      id: 'tgrant-1',
      origin: 'https://crm.acme.test',
      tabId: 7,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-7',
      accountId: 'acc_1',
      grantedAt: '2026-12-13T00:00:00Z',
      active: true,
    };
    const harness = await bootBackgroundWithMockChrome({
      initialSessionData: {
        [TAB_CONSENT_STORAGE_KEY]: [grant],
      },
    });

    // Content script on consented tab checks consent for a DIFFERENT navigation destination:
    // must NOT inherit consent from sender.tab.url!
    const navDestRes = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.tab.check_consent',
        url: 'https://other-site.test/secret',
        botId: 'atlas',
        sessionId: 'sess-7',
      },
      {
        id: 'ext-hugo-test',
        tab: { id: 7, url: 'https://crm.acme.test/leads' },
      },
    )) as { ok: boolean; result?: { allowed: boolean; code?: string } };

    expect(navDestRes.ok).toBe(true);
    expect(navDestRes.result?.allowed).toBe(false);
    expect(navDestRes.result?.code).toBe('consent_required');

    // Checking the consented origin itself still succeeds using sender.tab.id
    const sameOriginRes = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.tab.check_consent',
        url: 'https://crm.acme.test/leads/2',
        botId: 'atlas',
        sessionId: 'sess-7',
      },
      {
        id: 'ext-hugo-test',
        tab: { id: 7, url: 'https://crm.acme.test/leads' },
      },
    )) as { ok: boolean; result?: { allowed: boolean } };

    expect(sameOriginRes.ok).toBe(true);
    expect(sameOriginRes.result?.allowed).toBe(true);

    // Restricted site MUST report blocked_site even when botId/sessionId are missing!
    const blockedRes = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.tab.check_consent',
        url: 'https://secure.chase.com/dashboard',
      },
      {
        id: 'ext-hugo-test',
        tab: { id: 7, url: 'https://crm.acme.test/leads' },
      },
    )) as { ok: boolean; result?: { allowed: boolean; code?: string; category?: string } };

    expect(blockedRes.ok).toBe(true);
    expect(blockedRes.result?.allowed).toBe(false);
    expect(blockedRes.result?.code).toBe('blocked_site');
    expect(blockedRes.result?.category).toBe('banking');
  });

  it('Finding #2: session storage changes from consent.html notify tabs with strictly per-tab filtered grants', async () => {
    const harness = await bootBackgroundWithMockChrome({});
    const grantTab7: TabConsentGrant = {
      id: 'tgrant-7',
      origin: 'https://crm.acme.test',
      tabId: 7,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-7',
      accountId: 'acc_secret_7',
      grantedAt: '2026-12-13T00:00:00Z',
      active: true,
    };
    const grantTab99: TabConsentGrant = {
      id: 'tgrant-99',
      origin: 'https://docs.other.test',
      tabId: 99,
      botId: 'scout',
      botName: 'Scout',
      sessionId: 'sess-99',
      accountId: 'acc_secret_99',
      grantedAt: '2026-12-13T00:00:00Z',
      active: true,
    };

    // Grant both tabs via chrome.storage.session change
    harness.emitStorageChange(
      {
        [TAB_CONSENT_STORAGE_KEY]: {
          oldValue: [],
          newValue: [grantTab7, grantTab99],
        },
      },
      'session',
    );

    const msgFor7 = harness.sentTabMessages.find((m) => m.tabId === 7)?.message as {
      type: string;
      grants: TabConsentGrant[];
    };
    const msgFor99 = harness.sentTabMessages.find((m) => m.tabId === 99)?.message as {
      type: string;
      grants: TabConsentGrant[];
    };
    expect(msgFor7?.type).toBe('hugo.ext.tab.consents_updated');
    expect(msgFor7?.grants).toHaveLength(1);
    expect(msgFor7?.grants[0]?.tabId).toBe(7);
    expect(msgFor7?.grants.some((g) => g.tabId === 99)).toBe(false);
    expect(msgFor99?.grants).toHaveLength(1);
    expect(msgFor99?.grants[0]?.tabId).toBe(99);

    // Revoking all grants from consent.html (writing revoked/empty list to session) notifies BOTH tabs
    harness.sentTabMessages.length = 0;
    harness.emitStorageChange(
      {
        [TAB_CONSENT_STORAGE_KEY]: {
          oldValue: [grantTab7, grantTab99],
          newValue: [
            { ...grantTab7, active: false, revokedAt: '2026-12-13T00:05:00Z' },
            { ...grantTab99, active: false, revokedAt: '2026-12-13T00:05:00Z' },
          ],
        },
      },
      'session',
    );

    expect(harness.sentTabMessages.map((m) => m.tabId).sort((a, b) => a - b)).toEqual([7, 99]);
    const revokedMsg7 = harness.sentTabMessages.find((m) => m.tabId === 7)?.message as {
      grants: TabConsentGrant[];
    };
    expect(revokedMsg7.grants).toHaveLength(1);
    expect(revokedMsg7.grants[0]?.active).toBe(false);
  });

  it('Finding #6: sequence-guarded refreshContextMenus drops stale slow listBots after unpairing with zero duplicate menu IDs', async () => {
    let resolveStaleBots!: (res: Record<string, unknown>) => void;
    let listBotsCall = 0;

    const harness = await bootBackgroundWithMockChrome({
      sendNativeMessage: async (_host, message) => {
        if (message.type === 'ping') {
          return { id: message.id, ok: true, status: 200 };
        }
        if (message.path === '/api/v1/bots') {
          listBotsCall += 1;
          if (listBotsCall === 1) {
            return new Promise((resolve) => {
              resolveStaleBots = resolve;
            });
          }
          // Second call (after unpair): empty bots
          return { id: message.id, ok: true, status: 200, body: { items: [] } };
        }
        return { id: message.id, ok: true, status: 200, body: {} };
      },
    });

    // Wait briefly so first listBots call is in-flight
    await new Promise((r) => setTimeout(r, 20));
    expect(listBotsCall).toBe(1);

    // Trigger unpair refresh (seq = 2) which resolves immediately with []
    harness.emitStorageChange(
      {
        [STORAGE_KEYS.pairedDevice]: { oldValue: { device_id: 'd1' }, newValue: undefined },
      },
      'local',
    );
    await new Promise((r) => setTimeout(r, 20));
    expect(listBotsCall).toBe(2);
    expect(Array.from(harness.activeMenuIds)).toEqual(['hugo-send-root']);

    // Now resolve the STALE first listBots call with bots — must be ignored!
    resolveStaleBots({
      id: 'stale',
      ok: true,
      status: 200,
      body: { items: [{ id: 'stale_bot', name: 'Stale Bot' }] },
    });
    await new Promise((r) => setTimeout(r, 20));

    expect(Array.from(harness.activeMenuIds)).toEqual(['hugo-send-root']);
    expect(harness.duplicateMenuIds).toHaveLength(0);
  });

  it('Bugbot R3a (#1): treats extension tab pages (extras.html/consent.html) as privileged and passes through registerBackgroundRuntime messages without calling sendResponse', async () => {
    const grant: TabConsentGrant = {
      id: 'tgrant-r3',
      origin: 'https://crm.acme.test',
      tabId: 7,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-7',
      accountId: 'acc_1',
      grantedAt: '2026-12-13T00:00:00Z',
      active: true,
    };
    const harness = await bootBackgroundWithMockChrome({
      initialSessionData: {
        [TAB_CONSENT_STORAGE_KEY]: [grant],
      },
      sendNativeMessage: async (_host, message) => {
        if (message.type === 'ping') {
          return { id: message.id, ok: true, status: 200 };
        }
        if (message.path === '/api/v1/bots') {
          return {
            id: message.id,
            ok: true,
            status: 200,
            body: { items: [{ id: 'bot_atlas', name: 'Atlas' }] },
          };
        }
        return { id: message.id, ok: true, status: 200, body: {} };
      },
    });

    const extrasTabSender = {
      id: 'ext-hugo-test',
      url: 'chrome-extension://ext-hugo-test/extras.html',
      tab: {
        id: 12,
        url: 'chrome-extension://ext-hugo-test/extras.html',
      },
    };
    const consentTabSender = {
      id: 'ext-hugo-test',
      url: 'chrome-extension://ext-hugo-test/consent.html',
      tab: {
        id: 13,
        url: 'chrome-extension://ext-hugo-test/consent.html',
      },
    };
    const contentScriptSender = {
      id: 'ext-hugo-test',
      url: 'https://crm.acme.test/leads',
      tab: { id: 7, url: 'https://crm.acme.test/leads' },
    };

    // 1. extras.html opened in a browser tab is privileged and can call hugo.ext.rules.match.
    const rulesRes = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.rules.match',
        url: 'https://crm.acme.test/leads',
        botId: 'bot_atlas',
      },
      extrasTabSender,
    )) as { ok: boolean; result?: { blocked: boolean; matches: unknown[] } };
    expect(rulesRes.ok).toBe(true);
    expect(rulesRes.result?.blocked).toBe(false);

    // 2. consent.html opened in a browser tab can revoke another tabId (not pinned to its own tab 13).
    const revokeRes = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.tab.revoke_tab',
        tabId: 7,
      },
      consentTabSender,
    )) as { ok: boolean; count?: number };
    expect(revokeRes).toEqual({ ok: true, count: 1 });

    // 3. Untrusted content script is still refused privileged operations.
    const deniedRes = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.rules.match',
        url: 'https://crm.acme.test/leads',
      },
      contentScriptSender,
    )) as { ok: boolean; error?: string };
    expect(deniedRes).toEqual({
      ok: false,
      error: 'privileged_message_requires_extension_context',
    });

    // 4. Messages owned by registerBackgroundRuntime (hugo.ext.status, hugo.ext.list_bots)
    // must NOT be hijacked by background.ts's listener, even when sent from an extension tab or content tab.
    const statusDetailed = await harness.dispatchRuntimeMessageDetailed(
      { type: 'hugo.ext.status' },
      extrasTabSender,
    );
    expect(statusDetailed.responseCount).toBe(1);
    expect(statusDetailed.returnValues).toEqual([true, undefined]);
    expect(statusDetailed.response).toMatchObject({
      ok: true,
      state: { mode: 'native' },
    });

    const listBotsDetailed = await harness.dispatchRuntimeMessageDetailed(
      { type: 'hugo.ext.list_bots' },
      extrasTabSender,
    );
    expect(listBotsDetailed.responseCount).toBe(1);
    expect(listBotsDetailed.returnValues).toEqual([true, undefined]);
    expect(listBotsDetailed.response).toMatchObject({
      ok: true,
      result: { kind: 'ok', bots: [{ id: 'bot_atlas', name: 'Atlas' }] },
    });
  });

  it('Bugbot R3a (#2): check_consent evaluates blocklist on sender.tab.url and sender.url for content scripts while excluding about:blank and chrome-extension://', async () => {
    const grant: TabConsentGrant = {
      id: 'tgrant-crm',
      origin: 'https://crm.acme.test',
      tabId: 7,
      botId: 'atlas',
      botName: 'Atlas',
      sessionId: 'sess-7',
      accountId: 'acc_1',
      grantedAt: '2026-12-13T00:00:00Z',
      active: true,
    };
    const harness = await bootBackgroundWithMockChrome({
      initialSessionData: {
        [TAB_CONSENT_STORAGE_KEY]: [grant],
      },
    });

    // Content script on a blocked tab passes an allowed req.url -> MUST be refused as blocked_site!
    const spoofedFromBlockedTab = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.tab.check_consent',
        url: 'https://crm.acme.test/leads',
        botId: 'atlas',
        sessionId: 'sess-7',
      },
      {
        id: 'ext-hugo-test',
        url: 'https://secure.chase.com/accounts',
        tab: { id: 7, url: 'https://secure.chase.com/accounts' },
      },
    )) as { ok: boolean; result?: { allowed: boolean; code?: string; category?: string } };
    expect(spoofedFromBlockedTab.ok).toBe(true);
    expect(spoofedFromBlockedTab.result?.allowed).toBe(false);
    expect(spoofedFromBlockedTab.result?.code).toBe('blocked_site');
    expect(spoofedFromBlockedTab.result?.category).toBe('banking');

    // Content script inside a blocked frame on an allowed tab passes an allowed req.url -> MUST be refused!
    const spoofedFromBlockedFrame = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.tab.check_consent',
        url: 'https://crm.acme.test/leads',
        botId: 'atlas',
        sessionId: 'sess-7',
      },
      {
        id: 'ext-hugo-test',
        url: 'https://vault.1password.com/embed',
        tab: { id: 7, url: 'https://crm.acme.test/leads' },
      },
    )) as { ok: boolean; result?: { allowed: boolean; code?: string; category?: string } };
    expect(spoofedFromBlockedFrame.ok).toBe(true);
    expect(spoofedFromBlockedFrame.result?.allowed).toBe(false);
    expect(spoofedFromBlockedFrame.result?.code).toBe('blocked_site');
    expect(spoofedFromBlockedFrame.result?.category).toBe('password_managers');

    // Content script in an about:blank frame on an allowed tab is NOT falsely blocked by about:blank.
    const blankSubframeAllowed = (await harness.dispatchRuntimeMessage(
      {
        type: 'hugo.ext.tab.check_consent',
        url: 'https://crm.acme.test/leads',
        botId: 'atlas',
        sessionId: 'sess-7',
      },
      {
        id: 'ext-hugo-test',
        url: 'about:blank',
        tab: { id: 7, url: 'https://crm.acme.test/leads' },
      },
    )) as { ok: boolean; result?: { allowed: boolean } };
    expect(blankSubframeAllowed.ok).toBe(true);
    expect(blankSubframeAllowed.result?.allowed).toBe(true);
  });
});
