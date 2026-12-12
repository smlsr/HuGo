import {
  ExtensionConnection,
  createDefaultExtensionStorage,
} from '../src/core/index.ts';

async function syncActionBadge(connection: ExtensionConnection): Promise<void> {
  const state = await connection.resolveConnection();
  if (typeof chrome === 'undefined' || !chrome.action?.setBadgeText) {
    return;
  }
  switch (state.mode) {
    case 'native':
      await chrome.action.setBadgeText({ text: 'LOC' });
      break;
    case 'cloud':
      await chrome.action.setBadgeText({ text: 'CLD' });
      break;
    case 'unpaired':
      await chrome.action.setBadgeText({ text: 'PAIR' });
      break;
    default: {
      const exhaustive: never = state;
      throw new Error(`Unhandled connection mode: ${String(exhaustive)}`);
    }
  }
}

export default defineBackground(() => {
  const storage = createDefaultExtensionStorage();
  const connection = new ExtensionConnection({ storage });

  void syncActionBadge(connection);

  if (typeof chrome !== 'undefined' && chrome.runtime?.onStartup) {
    chrome.runtime.onStartup.addListener(() => {
      void syncActionBadge(connection);
    });
  }

  if (typeof chrome !== 'undefined' && chrome.runtime?.onInstalled) {
    chrome.runtime.onInstalled.addListener(() => {
      void syncActionBadge(connection);
    });
  }

  if (typeof chrome !== 'undefined' && chrome.runtime?.onMessage) {
    chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
      if (!message || typeof message !== 'object' || !('type' in message)) {
        return false;
      }
      const req = message as { type: string };
      if (req.type === 'hugo.ext.status') {
        void connection
          .resolveConnection()
          .then((state) => sendResponse({ ok: true, state }))
          .catch((err: unknown) =>
            sendResponse({
              ok: false,
              error: err instanceof Error ? err.message : String(err),
            }),
          );
        return true;
      }
      if (req.type === 'hugo.ext.list_bots') {
        void connection
          .listBots()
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
  }
});
