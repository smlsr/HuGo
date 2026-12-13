import '@hugo/tokens/css';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import {
  ExtensionConnection,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
  createDefaultSessionStorage,
} from '../../src/core/index.ts';
import { ExtensionApiClient } from '../../src/send/index.ts';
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
const permissionsManager = createDefaultOriginPermissionManager();
const connection = new ExtensionConnection({
  storage: local,
  permissions: permissionsManager,
});
const api = new ExtensionApiClient({
  storage: local,
  connection,
  permissions: permissionsManager,
});
const consent = new TabConsentManager({ sessionStorage });
const pendingRequest = parsePendingRequestFromSearch(window.location.search);

const root = document.getElementById('root');
if (root) {
  createRoot(root).render(
    <StrictMode>
      <ExtensionTabConsentPage
        consent={consent}
        pendingRequest={pendingRequest}
        permissionsManager={permissionsManager}
        loadPermissions={async () => {
          const res = await api.getMyPermissions();
          return res.ok ? res.data : null;
        }}
      />
    </StrictMode>,
  );
}
