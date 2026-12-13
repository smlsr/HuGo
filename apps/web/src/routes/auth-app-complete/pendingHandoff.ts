export const PENDING_HANDOFF_STORAGE_KEY = 'hugo.app_auth.pending_handoff';
export const HANDOFF_KEY_SESSION_STORAGE_KEY = 'hugo.app_auth.handoff_key';
export const PENDING_HANDOFF_TTL_MS = 600_000;

const ULID_PATTERN = /^[0-9A-HJKMNP-TV-Z]{26}$/;

interface StoredPendingHandoff {
  id: string;
  exp: number;
}

export function isValidHandoffId(raw: unknown): raw is string {
  return typeof raw === 'string' && ULID_PATTERN.test(raw.trim());
}

function getStorage(): Storage | null {
  try {
    if (typeof window !== 'undefined' && window.localStorage) {
      return window.localStorage;
    }
  } catch {
    return null;
  }
  return null;
}

/**
 * Persists a validated handoff ULID for up to 10 minutes across password,
 * magic-link, or SSO login round trips so the first authenticated route
 * resumes `/auth/app-complete?handoff=<id>`.
 */
export function rememberPendingHandoff(id: string, now = Date.now()): void {
  const trimmed = id.trim();
  if (!isValidHandoffId(trimmed)) {
    return;
  }
  const storage = getStorage();
  if (!storage) {
    return;
  }
  const entry: StoredPendingHandoff = {
    id: trimmed,
    exp: now + PENDING_HANDOFF_TTL_MS,
  };
  try {
    storage.setItem(PENDING_HANDOFF_STORAGE_KEY, JSON.stringify(entry));
  } catch {
    // Ignore storage quota or private-mode failures.
  }
}

/**
 * Reads and removes any pending handoff ULID, returning it only when valid and
 * unexpired.
 */
export function takePendingHandoff(now = Date.now()): string | undefined {
  const storage = getStorage();
  if (!storage) {
    return undefined;
  }
  let raw: string | null = null;
  try {
    raw = storage.getItem(PENDING_HANDOFF_STORAGE_KEY);
    storage.removeItem(PENDING_HANDOFF_STORAGE_KEY);
  } catch {
    return undefined;
  }
  if (!raw) {
    return undefined;
  }
  try {
    const parsed = JSON.parse(raw) as Partial<StoredPendingHandoff>;
    if (
      isValidHandoffId(parsed.id) &&
      typeof parsed.exp === 'number' &&
      Number.isFinite(parsed.exp) &&
      parsed.exp > now
    ) {
      return parsed.id.trim();
    }
  } catch {
    return undefined;
  }
  return undefined;
}

export function clearPendingHandoff(): void {
  const storage = getStorage();
  if (storage) {
    try {
      storage.removeItem(PENDING_HANDOFF_STORAGE_KEY);
    } catch {
      // Ignore storage failures.
    }
  }
  clearHandoffKey();
}

function getSessionStorage(): Storage | null {
  try {
    if (typeof window !== 'undefined' && window.sessionStorage) {
      return window.sessionStorage;
    }
  } catch {
    return null;
  }
  return null;
}

/**
 * Extracts `#handoff_key=<key>` from the current URL fragment, stores it in
 * `sessionStorage` (tab-scoped, never sent to the server), and strips the
 * fragment immediately via `history.replaceState`.
 */
export function captureHandoffKeyFromFragment(): string | undefined {
  if (typeof window === 'undefined' || !window.location) {
    return undefined;
  }
  const rawHash = window.location.hash;
  if (!rawHash || rawHash.length <= 1) {
    return peekHandoffKey();
  }
  const params = new URLSearchParams(rawHash.slice(1));
  const key = params.get('handoff_key')?.trim();
  if (!key) {
    return peekHandoffKey();
  }
  const ss = getSessionStorage();
  if (ss) {
    try {
      ss.setItem(HANDOFF_KEY_SESSION_STORAGE_KEY, key);
    } catch {
      // Ignore sessionStorage failures.
    }
  }
  try {
    if (window.history && typeof window.history.replaceState === 'function') {
      const cleanUrl = `${window.location.pathname}${window.location.search}`;
      window.history.replaceState(window.history.state, '', cleanUrl);
    }
  } catch {
    // Ignore history API errors in non-browser test environments.
  }
  return key;
}

export function rememberHandoffKey(key: string): void {
  const trimmed = key.trim();
  if (!trimmed) {
    return;
  }
  const ss = getSessionStorage();
  if (!ss) {
    return;
  }
  try {
    ss.setItem(HANDOFF_KEY_SESSION_STORAGE_KEY, trimmed);
  } catch {
    // Ignore sessionStorage failures.
  }
}

export function peekHandoffKey(): string | undefined {
  const ss = getSessionStorage();
  if (!ss) {
    return undefined;
  }
  try {
    const val = ss.getItem(HANDOFF_KEY_SESSION_STORAGE_KEY)?.trim();
    return val ? val : undefined;
  } catch {
    return undefined;
  }
}

export function clearHandoffKey(): void {
  const ss = getSessionStorage();
  if (!ss) {
    return;
  }
  try {
    ss.removeItem(HANDOFF_KEY_SESSION_STORAGE_KEY);
  } catch {
    // Ignore sessionStorage failures.
  }
}
