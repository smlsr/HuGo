export {
  TAB_CONSENT_STORAGE_KEY,
  TabConsentManager,
  type ConsentChangeListener,
  type ConsentCheckResult,
  type ConsentGrantResult,
  type TabConsentClient,
  type TabConsentGrant,
  type TabConsentManagerOptions,
} from './consent-store.ts';
export {
  ExtensionTabConsentPage,
  loadConsentPermissions,
  type PendingTabConsentRequest,
  type TabConsentPageProps,
} from './consent.tsx';
export {
  HUGO_TAB_BANNER_ID,
  TabContentController,
  hideControlBanner,
  isControlBannerVisible,
  isSensitiveElement,
  normalizeRef,
  renderCompactSnapshotTree,
  showControlBanner,
  type TabAccessibilitySnapshot,
  type TabActionRequest,
  type TabActionResult,
  type TabContentControllerOptions,
  type TabSnapshotNode,
} from './content.ts';
export {
  ConsoleTabLogger,
  MemoryTabLogger,
  createTabLogEvent,
  type ExtTabLogEvent,
  type ExtTabLogger,
  type TabLogOutcome,
} from './logging.ts';
