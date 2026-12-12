import {
  ExtensionConnection,
  ExtensionPairingClient,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
  createDefaultSessionStorage,
  registerBackgroundRuntime,
} from '../src/core/index.ts';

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

  registerBackgroundRuntime({ connection, pairing });
});
