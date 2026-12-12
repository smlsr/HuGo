import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import {
  ExtensionConnection,
  ExtensionPairingClient,
  ExtensionPopup,
  createDefaultExtensionStorage,
} from '../../src/core/index.ts';
import './style.css';

const storage = createDefaultExtensionStorage();
const connection = new ExtensionConnection({ storage });
const pairing = new ExtensionPairingClient({ storage });

const rootEl = document.getElementById('root');
if (rootEl) {
  createRoot(rootEl).render(
    <StrictMode>
      <ExtensionPopup connection={connection} pairing={pairing} />
    </StrictMode>,
  );
}
