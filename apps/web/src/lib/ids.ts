/**
 * Shared ULID and agent `@address` validators for CR-018 collaboration UIs.
 */
export const ULID_RE = /^[0-9A-HJKMNP-TV-Z]{26}$/;

export const AGENT_ADDRESS_RE =
  /^@([a-z][a-z0-9-]{1,39}:)?[a-z][a-z0-9-]{1,31}(\/[a-z][a-z0-9-]{1,47})?$/;

export function isUlid(value: string | undefined | null): value is string {
  return typeof value === 'string' && ULID_RE.test(value.trim());
}

export function isValidAgentAddress(value: string | undefined | null): value is string {
  return typeof value === 'string' && AGENT_ADDRESS_RE.test(value.trim());
}
