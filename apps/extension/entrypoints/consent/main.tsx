import '@hugo/tokens/css';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import {
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
  createDefaultSessionStorage,
} from '../../src/core/index.ts';
import {
  ExtensionTabConsentPage,
  TabConsentManager,
  type PendingTabConsentRequest,
} from '../../src/tab/index.ts';

function parsePendingRequestFromSearch(
  search: string,
): PendingTabConsentRequest | undefined {
  const params = new URLSearchParams(search);
  const url = (params.get('url') ?? '').trim();
  const botId = (params.get('botId') ?? '').trim();
  const sessionId = (params.get('sessionId') ?? '').trim();
  const tabIdRaw = params.get('tabId');
  const tabId = tabIdRaw !== null ? Number(tabIdRaw) : NaN;
  if (!url || !botId || !sessionId || !Number.isFinite(tabId)) {
    return undefined;
  }
  return {
    url,
    tabId,
    botId,
    botName: (params.get('botName') ?? '').trim() || botId,
    sessionId,
    ...(params.get('tabTitle') ? { tabTitle: params.get('tabTitle')! } : {}),
  };
}

const local = createDefaultExtensionStorage();
const sessionStorage = createDefaultSessionStorage(local);
const consent = new TabConsentManager({ sessionStorage });
const permissionsManager = createDefaultOriginPermissionManager();
const pendingRequest = parsePendingRequestFromSearch(window.location.search);

const root = document.getElementById('root');
if (root) {
  createRoot(root).render(
    <StrictMode>
      <ExtensionTabConsentPage
        consent={consent}
        pendingRequest={pendingRequest}
        permissionsManager={permissionsManager}
      />
    </StrictMode>,
  );
}
