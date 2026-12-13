import {
  ExtensionConnection,
  ExtensionPairingClient,
  STORAGE_KEYS,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
  createDefaultSessionStorage,
  registerBackgroundRuntime,
} from '../src/core/index.ts';
import {
  ExtensionApiClient,
  handleContextMenuSend,
  registerSendContextMenus,
  type ActiveTabLike,
  type ContextMenuClickInfoLike,
  type ScreenshotCaptureApi,
} from '../src/send/index.ts';
import { TabConsentManager } from '../src/tab/index.ts';
import { ExtensionMcpOAuthHelper, PageRuleStore } from '../src/extras/index.ts';

interface RuntimeSenderLike {
  readonly id?: string;
  readonly tab?: {
    readonly id?: number;
    readonly url?: string;
  };
}

export default defineBackground(() => {
  const storage = createDefaultExtensionStorage();
  const sessionStorage = createDefaultSessionStorage(storage);
  const permissions = createDefaultOriginPermissionManager();
  const connection = new ExtensionConnection({ storage, permissions });
  const pairing = new ExtensionPairingClient({
    storage,
    sessionStorage,
    permissions,
  });
  const api = new ExtensionApiClient({ storage, connection, permissions });
  const consents = new TabConsentManager({ sessionStorage });
  const oauth = new ExtensionMcpOAuthHelper({ api });
  const ruleStore = new PageRuleStore({ storage });

  registerBackgroundRuntime({ connection, pairing });

  const chromeObj = (
    globalThis as {
      chrome?: {
        contextMenus?: Parameters<typeof registerSendContextMenus>[0] & {
          onClicked?: {
            addListener?: (
              fn: (info: ContextMenuClickInfoLike, tab?: ActiveTabLike) => void,
            ) => void;
          };
        };
        tabs?: {
          captureVisibleTab?: (
            windowId: number,
            options: { format?: 'png' | 'jpeg' },
          ) => Promise<string>;
          sendMessage?: (tabId: number, message: unknown) => Promise<unknown>;
        };
        scripting?: {
          executeScript?: (injection: {
            target: { tabId: number };
            func: () => string;
          }) => Promise<Array<{ result?: unknown }>>;
        };
        storage?: {
          onChanged?: {
            addListener?: (
              fn: (
                changes: Record<string, unknown>,
                areaName: string,
              ) => void,
            ) => void;
          };
        };
        runtime?: {
          id?: string;
          onMessage?: {
            addListener?: (
              fn: (
                message: unknown,
                sender: RuntimeSenderLike | undefined,
                sendResponse: (response: unknown) => void,
              ) => boolean | void,
            ) => void;
          };
        };
      };
    }
  ).chrome;

  const refreshContextMenus = (): void => {
    if (!chromeObj?.contextMenus) return;
    void connection
      .listBots()
      .then((res) => registerSendContextMenus(chromeObj.contextMenus, res.bots))
      .catch(() => registerSendContextMenus(chromeObj.contextMenus, []));
  };

  refreshContextMenus();

  chromeObj?.storage?.onChanged?.addListener?.((changes, areaName) => {
    if (areaName !== 'local') return;
    if (
      STORAGE_KEYS.pairedDevice in changes ||
      STORAGE_KEYS.cloudBaseUrl in changes
    ) {
      refreshContextMenus();
    }
  });

  const screenshotCapture: ScreenshotCaptureApi | undefined =
    chromeObj?.tabs?.captureVisibleTab
      ? {
          captureVisibleTab: (windowId, options) =>
            chromeObj.tabs!.captureVisibleTab!(
              windowId ?? -2,
              options ?? { format: 'png' },
            ),
        }
      : undefined;

  const readPageText = async (tabId: number): Promise<string> => {
    if (typeof chromeObj?.scripting?.executeScript !== 'function') {
      return '';
    }
    try {
      const results = await chromeObj.scripting.executeScript({
        target: { tabId },
        func: () => {
          const clone = document.body?.cloneNode(true) as HTMLElement | null;
          if (!clone) return '';
          clone
            .querySelectorAll(
              'input[type="password"], [data-sensitive="true"], script, style, noscript',
            )
            .forEach((n) => n.remove());
          return (clone.innerText || clone.textContent || '')
            .replace(/\s+/g, ' ')
            .trim()
            .slice(0, 8000);
        },
      });
      const first = results?.[0]?.result;
      return typeof first === 'string' ? first : '';
    } catch {
      return '';
    }
  };

  chromeObj?.contextMenus?.onClicked?.addListener?.((info, tab) => {
    void handleContextMenuSend(info, tab, {
      api,
      screenshotCapture,
      readPageText,
    });
  });

  consents.subscribe((grants) => {
    const tabIds = new Set(grants.map((g) => g.tabId));
    for (const tabId of tabIds) {
      void chromeObj?.tabs
        ?.sendMessage?.(tabId, {
          type: 'hugo.ext.tab.consents_updated',
          grants,
        })
        ?.catch?.(() => {});
    }
  });

  chromeObj?.runtime?.onMessage?.addListener?.((message, sender, sendResponse) => {
    if (!message || typeof message !== 'object' || !('type' in message)) {
      return false;
    }

    const runtimeId = chromeObj.runtime?.id;
    if (runtimeId && sender?.id !== runtimeId) {
      sendResponse({ ok: false, error: 'unauthorized_sender' });
      return false;
    }

    const req = message as {
      type: string;
      tabId?: number;
      url?: string;
      serverId?: string;
      scopes?: string[];
      botId?: string;
      sessionId?: string;
      runId?: string;
      extraBlockedDomains?: string[];
    };

    if (req.type === 'hugo.ext.tab.check_consent') {
      const fromContentScript = Boolean(sender?.tab);
      const effectiveTabId = fromContentScript ? sender?.tab?.id : req.tabId;
      const effectiveUrl = fromContentScript ? sender?.tab?.url : req.url;
      if (
        typeof effectiveTabId !== 'number' ||
        !effectiveUrl ||
        !req.botId ||
        !req.sessionId
      ) {
        sendResponse({ ok: false, error: 'invalid_consent_check_request' });
        return false;
      }
      void consents
        .checkConsent({
          tabId: effectiveTabId,
          url: effectiveUrl,
          botId: req.botId,
          sessionId: req.sessionId,
          runId: req.runId,
          extraBlockedDomains: req.extraBlockedDomains,
        })
        .then((result) => sendResponse({ ok: true, result }))
        .catch((err: unknown) =>
          sendResponse({
            ok: false,
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      return true;
    }

    if (req.type === 'hugo.ext.tab.revoke_tab') {
      const fromContentScript = Boolean(sender?.tab);
      const effectiveTabId = fromContentScript ? sender?.tab?.id : req.tabId;
      if (typeof effectiveTabId !== 'number') {
        sendResponse({ ok: false, error: 'invalid_tab_id' });
        return false;
      }
      void consents
        .revokeTab(effectiveTabId)
        .then((count) => sendResponse({ ok: true, count }))
        .catch((err: unknown) =>
          sendResponse({
            ok: false,
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      return true;
    }

    // Privileged operations are restricted to trusted extension UI pages (never content scripts).
    if (sender?.tab) {
      sendResponse({ ok: false, error: 'privileged_message_requires_extension_context' });
      return false;
    }

    if (req.type === 'hugo.ext.oauth.complete' && req.serverId) {
      void oauth
        .completeMcpOAuth({
          serverId: req.serverId,
          scopes: req.scopes,
          botId: req.botId,
        })
        .then((result) => sendResponse({ ok: result.ok, result }))
        .catch((err: unknown) =>
          sendResponse({
            ok: false,
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      return true;
    }

    if (req.type === 'hugo.ext.rules.match' && req.url) {
      void ruleStore
        .matchUrl(req.url, { botId: req.botId })
        .then((result) => sendResponse({ ok: true, result }))
        .catch((err: unknown) =>
          sendResponse({
            ok: false,
            error: err instanceof Error ? err.message : String(err),
          }),
        );
      return true;
    }

    return false;
  });
});
