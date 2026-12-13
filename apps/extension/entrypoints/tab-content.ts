import {
  createDefaultExtensionStorage,
  createDefaultSessionStorage,
} from '../src/core/index.ts';
import {
  TabConsentManager,
  TabContentController,
  type TabActionRequest,
} from '../src/tab/index.ts';

export default defineUnlistedScript(() => {
  const local = createDefaultExtensionStorage();
  const sessionStorage = createDefaultSessionStorage(local);
  const consent = new TabConsentManager({ sessionStorage });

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
        const controller = new TabContentController({
          doc: document,
          tabId: req.tabId,
          botId: req.botId,
          botName: req.botName,
          sessionId: req.sessionId,
          runId: req.runId,
          consent,
        });
        void controller.execute(req.action).then((result) => {
          sendResponse(result);
        });
        return true;
      },
    );
  }
});
