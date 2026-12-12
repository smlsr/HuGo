import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import {
  ExtensionConnection,
  ExtensionPairingClient,
  ExtensionPopup,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
  createDefaultSessionStorage,
} from '../../src/core/index.ts';
import './style.css';

const storage = createDefaultExtensionStorage();
const sessionStorage = createDefaultSessionStorage(storage);
const permissions = createDefaultOriginPermissionManager();
const connection = new ExtensionConnection({ storage, permissions });
const pairing = new ExtensionPairingClient({
  storage,
  sessionStorage,
  permissions,
});

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode>
      <ExtensionPopup
        connection={connection}
        pairing={pairing}
        permissions={permissions}
      />
    </StrictMode>,
  );
}
