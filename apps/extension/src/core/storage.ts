import type { components } from '@hugo/api-client-ts';

export const DEFAULT_CLOUD_BASE_URL = 'https://hugo.localtest.me';

export const STORAGE_KEYS = {
  pairedDevice: 'hugo.ext.paired_device.v1',
  cloudBaseUrl: 'hugo.ext.cloud_base_url.v1',
  pendingPairing: 'hugo.ext.pending_pairing.v1',
  lastPairingOutcome: 'hugo.ext.last_pairing_outcome.v1',
  pairingControlEpoch: 'hugo.ext.pairing_control_epoch.v1',
} as const;

export interface PairedDeviceRecord {
  readonly device_id: string;
  readonly account_id: string;
  readonly account_slug?: string;
  readonly credential: string;
  readonly token_type: string;
  readonly expires_at: string;
  readonly cloud_base_url: string;
  readonly linked_at: string;
}

export interface PendingPairingRecord {
  readonly cloud_base_url: string;
  readonly device_name: string;
  readonly start: components['schemas']['DeviceLinkStartResponse'];
  readonly verification_url: string;
  readonly public_key_base64: string;
  readonly private_key_pkcs8_base64: string;
  readonly started_at?: string;
  readonly control_epoch?: number;
}

export type PairingOutcomeStatus =
  | 'pending'
  | 'linked'
  | 'expired'
  | 'refused'
  | 'offline'
  | 'error';

export interface LastPairingOutcomeRecord {
  readonly device_code: string;
  readonly status: PairingOutcomeStatus;
  readonly message: string;
  readonly at: string;
  readonly interval_seconds?: number;
}

export interface ExtensionStorage {
  get<T>(key: string): Promise<T | undefined>;
  set<T>(key: string, value: T): Promise<void>;
  remove(key: string): Promise<void>;
}

export class InMemoryExtensionStorage implements ExtensionStorage {
  private readonly store = new Map<string, unknown>();

  async get<T>(key: string): Promise<T | undefined> {
    return this.store.get(key) as T | undefined;
  }

  async set<T>(key: string, value: T): Promise<void> {
    this.store.set(key, value);
  }

  async remove(key: string): Promise<void> {
    this.store.delete(key);
  }
}

export class ChromeLocalStorage implements ExtensionStorage {
  async get<T>(key: string): Promise<T | undefined> {
    if (typeof chrome === 'undefined' || !chrome.storage?.local) {
      return undefined;
    }
    const result = await chrome.storage.local.get(key);
    return result[key] as T | undefined;
  }

  async set<T>(key: string, value: T): Promise<void> {
    if (typeof chrome === 'undefined' || !chrome.storage?.local) {
      return;
    }
    await chrome.storage.local.set({ [key]: value });
  }

  async remove(key: string): Promise<void> {
    if (typeof chrome === 'undefined' || !chrome.storage?.local) {
      return;
    }
    await chrome.storage.local.remove(key);
  }
}

export class ChromeSessionStorage implements ExtensionStorage {
  private readonly fallback: ExtensionStorage;

  constructor(fallback: ExtensionStorage = new ChromeLocalStorage()) {
    this.fallback = fallback;
  }

  private getArea(): chrome.storage.StorageArea | undefined {
    if (typeof chrome !== 'undefined' && chrome.storage?.session) {
      return chrome.storage.session;
    }
    return undefined;
  }

  async get<T>(key: string): Promise<T | undefined> {
    const area = this.getArea();
    if (!area) {
      return this.fallback.get<T>(key);
    }
    const result = await area.get(key);
    return result[key] as T | undefined;
  }

  async set<T>(key: string, value: T): Promise<void> {
    const area = this.getArea();
    if (!area) {
      await this.fallback.set(key, value);
      return;
    }
    await area.set({ [key]: value });
  }

  async remove(key: string): Promise<void> {
    const area = this.getArea();
    if (!area) {
      await this.fallback.remove(key);
      return;
    }
    await area.remove(key);
  }
}

export function createDefaultExtensionStorage(): ExtensionStorage {
  if (typeof chrome !== 'undefined' && chrome.storage?.local) {
    return new ChromeLocalStorage();
  }
  return new InMemoryExtensionStorage();
}

export function createDefaultSessionStorage(
  fallback?: ExtensionStorage,
): ExtensionStorage {
  if (typeof chrome !== 'undefined' && chrome.storage?.session) {
    return new ChromeSessionStorage(fallback ?? createDefaultExtensionStorage());
  }
  return fallback ?? new InMemoryExtensionStorage();
}

export function normalizeCloudBaseUrl(raw?: string): string {
  const trimmed = (raw ?? '').trim();
  if (!trimmed) {
    return DEFAULT_CLOUD_BASE_URL;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error('Cloud URL must be a valid http(s) origin');
  }
  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
    throw new Error('Cloud URL must use http or https');
  }
  return parsed.origin;
}

export function isTimestampExpired(
  expiresAt: string,
  nowMs: number = Date.now(),
): boolean {
  if (!expiresAt) {
    return false;
  }
  const expMs = Date.parse(expiresAt);
  if (Number.isNaN(expMs)) {
    return false;
  }
  return expMs <= nowMs;
}

export function isPairedRecordExpired(
  record: PairedDeviceRecord,
  nowMs: number = Date.now(),
): boolean {
  return isTimestampExpired(record.expires_at, nowMs);
}

export async function readPairedDevice(
  storage: ExtensionStorage,
  nowMs: number = Date.now(),
): Promise<PairedDeviceRecord | undefined> {
  const record = await storage.get<PairedDeviceRecord>(STORAGE_KEYS.pairedDevice);
  if (!record || !record.credential || !record.device_id || !record.account_id) {
    return undefined;
  }
  if (isPairedRecordExpired(record, nowMs)) {
    await storage.remove(STORAGE_KEYS.pairedDevice);
    return undefined;
  }
  return record;
}

export async function writePairedDevice(
  storage: ExtensionStorage,
  record: PairedDeviceRecord,
): Promise<void> {
  await storage.set(STORAGE_KEYS.pairedDevice, record);
}

export async function clearPairedDevice(storage: ExtensionStorage): Promise<void> {
  await storage.remove(STORAGE_KEYS.pairedDevice);
}

export async function readRawPendingPairing(
  sessionStorage: ExtensionStorage,
): Promise<PendingPairingRecord | undefined> {
  const record = await sessionStorage.get<PendingPairingRecord>(
    STORAGE_KEYS.pendingPairing,
  );
  if (
    !record ||
    !record.start?.device_code ||
    !record.start?.user_code ||
    !record.public_key_base64 ||
    !record.private_key_pkcs8_base64
  ) {
    return undefined;
  }
  return record;
}

export async function readPendingPairing(
  sessionStorage: ExtensionStorage,
  nowMs: number = Date.now(),
): Promise<PendingPairingRecord | undefined> {
  const record = await readRawPendingPairing(sessionStorage);
  if (!record) {
    return undefined;
  }
  if (isTimestampExpired(record.start.expires_at, nowMs)) {
    await sessionStorage.remove(STORAGE_KEYS.pendingPairing);
    return undefined;
  }
  return record;
}

export async function writePendingPairing(
  sessionStorage: ExtensionStorage,
  record: PendingPairingRecord,
): Promise<void> {
  await sessionStorage.set(STORAGE_KEYS.pendingPairing, record);
}

export async function clearPendingPairing(
  sessionStorage: ExtensionStorage,
): Promise<void> {
  await sessionStorage.remove(STORAGE_KEYS.pendingPairing);
}

/**
 * Removes the persisted pending pairing session only if its `device_code`
 * matches `expectedDeviceCode` (preventing a stale in-flight poll from wiping
 * a newer replacement pairing session and private key).
 */
export async function clearPendingPairingIfMatches(
  sessionStorage: ExtensionStorage,
  expectedDeviceCode: string,
): Promise<boolean> {
  const current = await sessionStorage.get<PendingPairingRecord>(
    STORAGE_KEYS.pendingPairing,
  );
  if (!current) {
    return false;
  }
  if (current.start?.device_code !== expectedDeviceCode) {
    return false;
  }
  await sessionStorage.remove(STORAGE_KEYS.pendingPairing);
  return true;
}

export async function readLastPairingOutcome(
  sessionStorage: ExtensionStorage,
): Promise<LastPairingOutcomeRecord | undefined> {
  const record = await sessionStorage.get<LastPairingOutcomeRecord>(
    STORAGE_KEYS.lastPairingOutcome,
  );
  if (!record || !record.device_code || !record.status) {
    return undefined;
  }
  return record;
}

export async function writeLastPairingOutcome(
  sessionStorage: ExtensionStorage,
  record: LastPairingOutcomeRecord,
): Promise<void> {
  await sessionStorage.set(STORAGE_KEYS.lastPairingOutcome, record);
}

export async function clearLastPairingOutcome(
  sessionStorage: ExtensionStorage,
): Promise<void> {
  await sessionStorage.remove(STORAGE_KEYS.lastPairingOutcome);
}

const monotonicEpochFloor = new WeakMap<ExtensionStorage, number>();

/**
 * Reads the monotonic pairing control epoch persisted in sessionStorage.
 * Incremented ONLY on explicit user/session actions (`startPairing`,
 * `cancelPairing`, `unpair`) and never by passive local clock expiry.
 */
export async function readPairingControlEpoch(
  sessionStorage: ExtensionStorage,
): Promise<number> {
  const raw = await sessionStorage.get<number>(STORAGE_KEYS.pairingControlEpoch);
  const stored =
    typeof raw === 'number' && Number.isFinite(raw) && raw >= 0 ? raw : 0;
  const floor = monotonicEpochFloor.get(sessionStorage) ?? 0;
  const effective = Math.max(stored, floor);
  if (effective > floor) {
    monotonicEpochFloor.set(sessionStorage, effective);
  }
  return effective;
}

export async function bumpPairingControlEpoch(
  sessionStorage: ExtensionStorage,
): Promise<number> {
  const current = await readPairingControlEpoch(sessionStorage);
  const next =
    Math.max(current, monotonicEpochFloor.get(sessionStorage) ?? 0) + 1;
  monotonicEpochFloor.set(sessionStorage, next);
  await sessionStorage.set(STORAGE_KEYS.pairingControlEpoch, next);
  return next;
}

export async function readCloudBaseUrl(storage: ExtensionStorage): Promise<string> {
  const saved = await storage.get<string>(STORAGE_KEYS.cloudBaseUrl);
  if (!saved) {
    return DEFAULT_CLOUD_BASE_URL;
  }
  try {
    return normalizeCloudBaseUrl(saved);
  } catch {
    return DEFAULT_CLOUD_BASE_URL;
  }
}

export async function writeCloudBaseUrl(
  storage: ExtensionStorage,
  rawUrl: string,
): Promise<string> {
  const normalized = normalizeCloudBaseUrl(rawUrl);
  await storage.set(STORAGE_KEYS.cloudBaseUrl, normalized);
  return normalized;
}
