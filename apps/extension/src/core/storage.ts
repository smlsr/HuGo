export const DEFAULT_CLOUD_BASE_URL = 'https://hugo.localtest.me';

export const STORAGE_KEYS = {
  pairedDevice: 'hugo.ext.paired_device.v1',
  cloudBaseUrl: 'hugo.ext.cloud_base_url.v1',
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

export function createDefaultExtensionStorage(): ExtensionStorage {
  if (typeof chrome !== 'undefined' && chrome.storage?.local) {
    return new ChromeLocalStorage();
  }
  return new InMemoryExtensionStorage();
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

export function isPairedRecordExpired(
  record: PairedDeviceRecord,
  nowMs: number = Date.now(),
): boolean {
  if (!record.expires_at) {
    return false;
  }
  const expMs = Date.parse(record.expires_at);
  if (Number.isNaN(expMs)) {
    return false;
  }
  return expMs <= nowMs;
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
