import {
  TabContentController,
  type ConsentChangeListener,
  type ConsentCheckResult,
  type TabActionRequest,
  type TabConsentClient,
  type TabConsentGrant,
} from '../src/tab/index.ts';

function createRuntimeConsentClient(): TabConsentClient {
  const listeners = new Set<ConsentChangeListener>();

  if (typeof chrome !== 'undefined' && chrome.runtime?.onMessage) {
    chrome.runtime.onMessage.addListener((message: unknown) => {
      if (
        message &&
        typeof message === 'object' &&
        (message as { type?: string }).type === 'hugo.ext.tab.consents_updated' &&
        Array.isArray((message as { grants?: unknown }).grants)
      ) {
        const grants = (message as { grants: TabConsentGrant[] }).grants;
        for (const listener of listeners) {
          listener(grants);
        }
      }
      return false;
    });
  }

  return {
    async checkConsent(params): Promise<ConsentCheckResult> {
      if (typeof chrome === 'undefined' || !chrome.runtime?.sendMessage) {
        return {
          allowed: false,
          code: 'consent_required',
          reason: 'Extension runtime messaging is unavailable to verify tab consent.',
        };
      }
      const resp = (await chrome.runtime.sendMessage({
        type: 'hugo.ext.tab.check_consent',
        tabId: params.tabId,
        url: params.url,
        botId: params.botId,
        sessionId: params.sessionId,
        runId: params.runId,
        extraBlockedDomains: params.extraBlockedDomains,
      })) as
        | { ok: true; result: ConsentCheckResult }
        | { ok: false; error?: string }
        | undefined;
      if (resp && resp.ok && resp.result) {
        return resp.result;
      }
      return {
        allowed: false,
        code: 'consent_required',
        reason:
          (resp && !resp.ok && resp.error) ||
          'consent_required: background consent verification failed.',
      };
    },
    async revokeTab(tabId: number): Promise<number> {
      if (typeof chrome === 'undefined' || !chrome.runtime?.sendMessage) {
        return 0;
      }
      const resp = (await chrome.runtime.sendMessage({
        type: 'hugo.ext.tab.revoke_tab',
        tabId,
      })) as { ok: boolean; count?: number } | undefined;
      return resp?.ok && typeof resp.count === 'number' ? resp.count : 0;
    },
    subscribe(listener: ConsentChangeListener): () => void {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}

export default defineUnlistedScript(() => {
  const consent = createRuntimeConsentClient();
  const controllers = new Map<string, TabContentController>();

  const getController = (req: {
    tabId: number;
    botId: string;
    botName?: string;
    sessionId: string;
    runId?: string;
  }): TabContentController => {
    const key = `${req.tabId}|${req.botId}|${req.sessionId}`;
    let controller = controllers.get(key);
    if (!controller) {
      controller = new TabContentController({
        doc: document,
        tabId: req.tabId,
        botId: req.botId,
        botName: req.botName,
        sessionId: req.sessionId,
        runId: req.runId,
        consent,
      });
      controllers.set(key, controller);
    }
    return controller;
  };

  if (typeof chrome !== 'undefined' && chrome.runtime?.onMessage) {
    chrome.runtime.onMessage.addListener(
      (message: unknown, _sender, sendResponse) => {
        if (
          !message ||
          typeof message !== 'object' ||
          (message as { type?: string }).type !== 'hugo.ext_tab.action'
        ) {
          return false;
        }
        const req = message as {
          tabId: number;
          botId: string;
          botName?: string;
          sessionId: string;
          runId?: string;
          action: TabActionRequest;
        };
        const controller = getController(req);
        void controller
          .execute(req.action)
          .then((result) => {
            sendResponse(result);
          })
          .catch((err: unknown) => {
            sendResponse({
              ok: false,
              errorCode: 'invalid_input',
              message: err instanceof Error ? err.message : String(err),
            });
          });
        return true;
      },
    );
  }
});
