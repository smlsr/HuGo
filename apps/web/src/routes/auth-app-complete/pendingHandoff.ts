export const PENDING_HANDOFF_STORAGE_KEY = 'hugo.app_auth.pending_handoff';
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
  if (!storage) {
    return;
  }
  try {
    storage.removeItem(PENDING_HANDOFF_STORAGE_KEY);
  } catch {
    // Ignore storage failures.
  }
}
