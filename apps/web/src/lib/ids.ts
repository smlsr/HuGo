/**
 * Shared ULID, routine fire ID, and agent `@address` validators for CR-018 collaboration UIs.
 */
export const ULID_RE = /^[0-9A-HJKMNP-TV-Z]{26}$/;

/** Canonical routine `fire_id`: 32-char lowercase hex SHA-256 prefix (`internal/routines/fire.FireID`). */
export const FIRE_ID_RE = /^[0-9a-f]{32}$/;

export const AGENT_ADDRESS_RE =
  /^@([a-z][a-z0-9-]{1,39}:)?[a-z][a-z0-9-]{1,31}(\/[a-z][a-z0-9-]{1,47})?$/;

export function isUlid(value: string | undefined | null): value is string {
  return typeof value === 'string' && ULID_RE.test(value.trim());
}

export function isFireId(value: string | undefined | null): value is string {
  return typeof value === 'string' && FIRE_ID_RE.test(value.trim());
}

export function isValidAgentAddress(value: string | undefined | null): value is string {
  return typeof value === 'string' && AGENT_ADDRESS_RE.test(value.trim());
}
