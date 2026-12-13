import {
  ExtensionConnection,
  ExtensionPairingClient,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
  createDefaultSessionStorage,
  registerBackgroundRuntime,
} from '../src/core/index.ts';
import {
  ExtensionApiClient,
  registerSendContextMenus,
} from '../src/send/index.ts';
import { TabConsentManager } from '../src/tab/index.ts';
import { ExtensionMcpOAuthHelper, PageRuleStore } from '../src/extras/index.ts';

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
        contextMenus?: Parameters<typeof registerSendContextMenus>[0];
        runtime?: {
          onMessage?: {
            addListener?: (
              fn: (
                message: unknown,
                sender: unknown,
                sendResponse: (response: unknown) => void,
              ) => boolean | void,
            ) => void;
          };
        };
      };
    }
  ).chrome;

  if (chromeObj?.contextMenus) {
    void connection
      .listBots()
      .then((res) => registerSendContextMenus(chromeObj.contextMenus, res.bots))
      .catch(() => registerSendContextMenus(chromeObj.contextMenus, []));
  }

  chromeObj?.runtime?.onMessage?.addListener?.((message, _sender, sendResponse) => {
    if (!message || typeof message !== 'object' || !('type' in message)) {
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
    };

    if (
      req.type === 'hugo.ext.tab.check_consent' &&
      typeof req.tabId === 'number' &&
      req.url &&
      req.botId &&
      req.sessionId
    ) {
      void consents
        .checkConsent({
          tabId: req.tabId,
          url: req.url,
          botId: req.botId,
          sessionId: req.sessionId,
        })
        .then((result) => sendResponse({ ok: true, result }))
        .catch((err: unknown) =>
          sendResponse({ ok: false, error: err instanceof Error ? err.message : String(err) }),
        );
      return true;
    }

    if (req.type === 'hugo.ext.oauth.complete' && req.serverId) {
      void oauth
        .completeMcpOAuth({ serverId: req.serverId, scopes: req.scopes, botId: req.botId })
        .then((result) => sendResponse({ ok: result.ok, result }))
        .catch((err: unknown) =>
          sendResponse({ ok: false, error: err instanceof Error ? err.message : String(err) }),
        );
      return true;
    }

    if (req.type === 'hugo.ext.rules.match' && req.url) {
      void ruleStore
        .matchUrl(req.url, { botId: req.botId })
        .then((result) => sendResponse({ ok: true, result }))
        .catch((err: unknown) =>
          sendResponse({ ok: false, error: err instanceof Error ? err.message : String(err) }),
        );
      return true;
    }

    return false;
  });
});
