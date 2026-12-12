export {
  EXTENSION_BUILD_INFO,
  resolveExtensionBuildInfo,
  type ExtensionBuildInfo,
} from './buildinfo.ts';
export {
  ChromeNativeMessagingTransport,
  ExtensionConnection,
  NATIVE_HOST_NAME,
  UnavailableNativeMessagingTransport,
  type Bot,
  type ConnectionState,
  type ExtensionConnectionOptions,
  type HealthInfo,
  type ListBotsResponse,
  type ListBotsResult,
  type NativeHostRequest,
  type NativeHostResponse,
  type NativeMessagingTransport,
} from './connection.ts';
export {
  ConsoleExtensionLogger,
  MemoryExtensionLogger,
  createShellLogEvent,
  type ExtensionLogEvent,
  type ExtensionLogOutcome,
  type ExtensionLogger,
} from './logging.ts';
export {
  EXTENSION_OPTIONAL_HOST_PERMISSIONS,
  EXTENSION_OPTIONAL_PERMISSIONS,
  EXTENSION_PERMISSIONS,
  buildExtensionManifest,
  formatManifestNumericVersion,
} from './manifest.ts';
export {
  DEFAULT_EXTENSION_DEVICE_NAME,
  DEVICE_LINK_PROOF_PREFIX,
  EXTENSION_DEVICE_KIND,
  ExtensionPairingClient,
  buildLinkVerificationUrl,
  createWebCryptoPairingCrypto,
  type ActivePairingSession,
  type DeviceLinkPollResponse,
  type DeviceLinkStartResponse,
  type PairingClientOptions,
  type PairingCrypto,
  type PairingKeyPair,
  type PairingPollOutcome,
} from './pair.ts';
export { ExtensionPopup, type ExtensionPopupProps } from './popup.tsx';
export {
  ChromeLocalStorage,
  DEFAULT_CLOUD_BASE_URL,
  InMemoryExtensionStorage,
  STORAGE_KEYS,
  clearPairedDevice,
  createDefaultExtensionStorage,
  isPairedRecordExpired,
  normalizeCloudBaseUrl,
  readCloudBaseUrl,
  readPairedDevice,
  writeCloudBaseUrl,
  writePairedDevice,
  type ExtensionStorage,
  type PairedDeviceRecord,
} from './storage.ts';
