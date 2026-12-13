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
  evaluateSiteBlocklist,
  extractSafeActivePageText,
  handleContextMenuSend,
  registerSendContextMenus,
  type ActiveTabLike,
  type ContextMenuClickInfoLike,
  type ScreenshotCaptureApi,
} from '../src/send/index.ts';
import {
  TAB_CONSENT_STORAGE_KEY,
  TabConsentManager,
  type TabConsentGrant,
} from '../src/tab/index.ts';
import { ExtensionMcpOAuthHelper, PageRuleStore } from '../src/extras/index.ts';

interface RuntimeSenderLike {
  readonly id?: string;
  readonly url?: string;
  readonly tab?: {
    readonly id?: number;
    readonly url?: string;
  };
}

interface RuntimeOriginLike {
  readonly id?: string;
  readonly getURL?: (path: string) => string;
}

const OWNED_BACKGROUND_MESSAGE_TYPES = new Set<string>([
  'hugo.ext.tab.check_consent',
  'hugo.ext.tab.revoke_tab',
  'hugo.ext.oauth.complete',
  'hugo.ext.rules.match',
]);

function isPrivilegedExtensionSender(
  sender: RuntimeSenderLike | undefined,
  runtime: RuntimeOriginLike | undefined,
): boolean {
  const runtimeId = runtime?.id;
  if (!runtimeId || sender?.id !== runtimeId) {
    return false;
  }
  const extensionOriginPrefix =
    typeof runtime?.getURL === 'function'
      ? runtime.getURL('')
      : `chrome-extension://${runtimeId}/`;
  if (!sender.tab) {
    if (sender.url && extensionOriginPrefix) {
      return sender.url.startsWith(extensionOriginPrefix);
    }
    return true;
  }
  if (!extensionOriginPrefix) {
    return false;
  }
  const senderUrl = sender.url ?? sender.tab.url ?? '';
  return senderUrl.startsWith(extensionOriginPrefix);
}

function shouldEvaluateSenderBlocklistUrl(
  candidate: string | undefined,
): candidate is string {
  if (typeof candidate !== 'string') {
    return false;
  }
  const trimmed = candidate.trim();
  if (!trimmed) {
    return false;
  }
  const lower = trimmed.toLowerCase();
  if (lower === 'about:blank' || lower.startsWith('chrome-extension://')) {
    return false;
  }
  return true;
}

function parseStoredConsentGrants(raw: unknown): TabConsentGrant[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  return raw.filter(
    (item): item is TabConsentGrant =>
      Boolean(item) &&
      typeof item === 'object' &&
      typeof (item as TabConsentGrant).id === 'string' &&
      typeof (item as TabConsentGrant).origin === 'string' &&
      typeof (item as TabConsentGrant).tabId === 'number',
  );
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
          getURL?: (path: string) => string;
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

  let menuRefreshSeq = 0;
  let menuWriteQueue: Promise<void> = Promise.resolve();

  const refreshContextMenus = (): void => {
    if (!chromeObj?.contextMenus) return;
    const seq = ++menuRefreshSeq;
    const menusApi = chromeObj.contextMenus;
    void connection
      .listBots()
      .then((res) => (res.kind === 'ok' ? res.bots : []))
      .catch(() => [])
      .then((bots) => {
        if (seq !== menuRefreshSeq) {
          return;
        }
        menuWriteQueue = menuWriteQueue.then(async () => {
          if (seq !== menuRefreshSeq) {
            return;
          }
          await registerSendContextMenus(menusApi, bots);
        });
        return menuWriteQueue;
      });
  };

  const trackedConsentTabIds = new Set<number>();

  const notifyConsentTabs = (
    nextGrants: readonly TabConsentGrant[],
    prevGrants: readonly TabConsentGrant[] = [],
  ): void => {
    const affectedTabIds = new Set<number>(trackedConsentTabIds);
    for (const grant of prevGrants) {
      affectedTabIds.add(grant.tabId);
    }
    for (const grant of nextGrants) {
      affectedTabIds.add(grant.tabId);
    }
    trackedConsentTabIds.clear();
    for (const grant of nextGrants) {
      if (grant.active && !grant.revokedAt) {
        trackedConsentTabIds.add(grant.tabId);
      }
    }
    for (const tabId of affectedTabIds) {
      const tabGrants = nextGrants.filter((g) => g.tabId === tabId);
      void chromeObj?.tabs
        ?.sendMessage?.(tabId, {
          type: 'hugo.ext.tab.consents_updated',
          grants: tabGrants,
        })
        ?.catch?.(() => {});
    }
  };

  refreshContextMenus();

  chromeObj?.storage?.onChanged?.addListener?.((changes, areaName) => {
    if (
      areaName === 'local' &&
      (STORAGE_KEYS.pairedDevice in changes ||
        STORAGE_KEYS.cloudBaseUrl in changes)
    ) {
      refreshContextMenus();
    }
    if (
      (areaName === 'session' || areaName === 'local') &&
      TAB_CONSENT_STORAGE_KEY in changes
    ) {
      const change = changes[TAB_CONSENT_STORAGE_KEY] as
        | { oldValue?: unknown; newValue?: unknown }
        | undefined;
      notifyConsentTabs(
        parseStoredConsentGrants(change?.newValue),
        parseStoredConsentGrants(change?.oldValue),
      );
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
        func: extractSafeActivePageText,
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
    notifyConsentTabs(grants);
  });

  chromeObj?.runtime?.onMessage?.addListener?.((message, sender, sendResponse) => {
    if (!message || typeof message !== 'object' || !('type' in message)) {
      return undefined;
    }

    const req = message as {
      type: unknown;
      tabId?: number;
      url?: string;
      serverId?: string;
      scopes?: string[];
      botId?: string;
      sessionId?: string;
      runId?: string;
      extraBlockedDomains?: string[];
    };

    if (
      typeof req.type !== 'string' ||
      !OWNED_BACKGROUND_MESSAGE_TYPES.has(req.type)
    ) {
      return undefined;
    }

    const runtimeId = chromeObj.runtime?.id;
    if (runtimeId && sender?.id !== runtimeId) {
      sendResponse({ ok: false, error: 'unauthorized_sender' });
      return false;
    }

    const privilegedSender = isPrivilegedExtensionSender(
      sender,
      chromeObj.runtime,
    );

    if (req.type === 'hugo.ext.tab.check_consent') {
      const fromContentScript = !privilegedSender;
      const effectiveTabId = fromContentScript ? sender?.tab?.id : req.tabId;
      const requestedUrl =
        typeof req.url === 'string' && req.url.trim() !== ''
          ? req.url.trim()
          : undefined;
      const effectiveUrl = requestedUrl ?? sender?.tab?.url ?? sender?.url;

      const urlsToEvaluate: string[] = [];
      if (fromContentScript) {
        for (const candidate of [sender?.tab?.url, sender?.url]) {
          if (shouldEvaluateSenderBlocklistUrl(candidate)) {
            const trimmed = candidate.trim();
            if (!urlsToEvaluate.includes(trimmed)) {
              urlsToEvaluate.push(trimmed);
            }
          }
        }
      }
      if (effectiveUrl && !urlsToEvaluate.includes(effectiveUrl)) {
        urlsToEvaluate.push(effectiveUrl);
      }

      for (const candidateUrl of urlsToEvaluate) {
        const decision = evaluateSiteBlocklist(
          candidateUrl,
          req.extraBlockedDomains,
        );
        if (decision.blocked || !decision.origin) {
          sendResponse({
            ok: true,
            result: {
              allowed: false,
              code: 'blocked_site',
              ...(decision.category ? { category: decision.category } : {}),
              reason:
                decision.reason ??
                'Blocked by non-overridable site policy: tab access is refused.',
            },
          });
          return false;
        }
      }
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
      const fromContentScript = !privilegedSender;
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
    if (!privilegedSender) {
      sendResponse({ ok: false, error: 'privileged_message_requires_extension_context' });
      return false;
    }

    if (req.type === 'hugo.ext.oauth.complete') {
      if (!req.serverId) {
        sendResponse({ ok: false, error: 'invalid_oauth_request' });
        return false;
      }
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

    if (req.type === 'hugo.ext.rules.match') {
      if (!req.url) {
        sendResponse({ ok: false, error: 'invalid_rules_match_request' });
        return false;
      }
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

    return undefined;
  });
});
