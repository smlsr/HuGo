import '@hugo/tokens/css';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import {
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
} from '../../src/core/index.ts';
import {
  ExtensionApiClient,
  ExtensionSidePanelChat,
} from '../../src/send/index.ts';

const storage = createDefaultExtensionStorage();
const permissions = createDefaultOriginPermissionManager();
const api = new ExtensionApiClient({ storage, permissions });

const root = document.getElementById('root');
if (root) {
  createRoot(root).render(
    <StrictMode>
      <ExtensionSidePanelChat api={api} />
    </StrictMode>,
  );
}
