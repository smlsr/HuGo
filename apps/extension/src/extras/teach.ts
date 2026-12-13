import type { components } from '@hugo/api-client-ts';
import {
  generateIdempotencyKey,
  type ExtensionApiClient,
} from '../send/client.ts';
import { evaluateSiteBlocklist } from '../send/blocklist.ts';
import { isSensitiveElement } from '../tab/content.ts';
import { logExtrasEvent, type ExtrasLogSink } from './logging.ts';

export type TeachSession = components['schemas']['TeachSession'];
export type TeachDraft = components['schemas']['TeachDraft'];

/**
 * Exact set of Teach event kinds defined in Go `internal/teach/recorder/event.go`.
 */
export const TEACH_EVENT_KINDS = [
  'navigate',
  'click',
  'input',
  'select',
  'key',
  'scroll',
  'upload',
  'download',
  'tab',
  'note',
  'snapshot',
] as const;

export type TeachEventKind = (typeof TEACH_EVENT_KINDS)[number];

/** Hard 10-minute recording cap per `docs/spec/DOMAIN-FLOWS.md` F6. */
export const TEACH_MAX_DURATION_MS = 10 * 60 * 1000;
export const TEACH_MAX_DURATION_SECONDS = 600;

const MAX_TARGET_NAME_LEN = 256;
const MAX_TARGET_TEXT_LEN = 512;
const MAX_TARGET_TEST_ID_LEN = 128;
const MAX_TARGET_CSS_LEN = 512;
const MAX_TARGET_LABEL_LEN = 256;
const MAX_TARGET_ANCESTORS = 16;
const MAX_EVENT_VALUE_LEN = 4096;
const MAX_EVENT_NOTE_LEN = 2048;
const MAX_EVENT_URL_LEN = 4096;
const MAX_EVENT_KEY_LEN = 64;
const DEFAULT_DUPLICATE_CLICK_WINDOW_MS = 400;
const DEFAULT_EXPECT_WITHIN_MS = 5000;
const REDACTED_PLACEHOLDER = '[REDACTED]';

/**
 * Exact TypeScript mirror of Go `internal/teach/recorder.Target`.
 */
export interface TeachRecorderTarget {
  role: string;
  name: string;
  text?: string;
  test_id?: string;
  css?: string;
  ancestors?: string[];
  label?: string;
}

/**
 * Exact TypeScript mirror of Go `internal/teach/recorder.Event`.
 * Every serialized JSONL line conforms byte-for-byte to `recorder.ReadEventsJSONL`.
 */
export interface TeachRecorderEvent {
  at: string;
  kind: TeachEventKind;
  url?: string;
  target?: TeachRecorderTarget;
  value?: string;
  key?: string;
  sensitive?: boolean;
  frame?: string;
  note?: string;
  x?: number;
  y?: number;
}

/**
 * Optional DOM metadata passed to defense-in-depth redaction; never serialized into events.jsonl.
 */
export interface TeachFieldMeta {
  input_type?: string;
  name?: string;
  id?: string;
  autocomplete?: string;
  placeholder?: string;
  aria_label?: string;
}

/**
 * Summary event projection accepted directly by Cloud API `stopTeachSession`
 * when events are sent inline alongside or instead of an uploaded `events_ref` blob.
 */
export interface CloudStopTeachEvent {
  kind: TeachEventKind;
  target?: string;
  url?: string;
  selector?: string;
  label?: string;
  text_hint?: string;
  timestamp?: string;
}

const SENSITIVE_AUTOCOMPLETE_TOKENS = new Set([
  'current-password',
  'new-password',
  'one-time-code',
  'cc-number',
  'cc-csc',
  'cc-exp',
  'cc-exp-month',
  'cc-exp-year',
  'cc-name',
  'cc-given-name',
  'cc-additional-name',
  'cc-family-name',
  'cc-type',
]);

const SENSITIVE_FIELD_RE =
  /\b(?:password|passwd|passphrase|passcode|pwd|pass|otp|totp|mfa|2fa|pin|token|secret|apikey|api key|private key|access key|client secret|signing key|credential|credentials|credit card|card number|card num|cc number|cc num|cvv|cvc|cvn|csc|security code|ssn|social security|tax id|routing number|routing num|account number|account num|bank account|iban|swift|one time code|verification code|auth code)\b/i;

const SENSITIVE_QUERY_PARAMS = new Set([
  'token',
  'access_token',
  'refresh_token',
  'id_token',
  'auth_token',
  'api_key',
  'apikey',
  'key',
  'secret',
  'client_secret',
  'password',
  'passwd',
  'passphrase',
  'pwd',
  'auth',
  'authorization',
  'code',
  'otp',
  'totp',
  'session',
  'session_id',
  'sid',
  'sig',
  'signature',
  'jwt',
  'bearer',
  'x-api-key',
  'x_api_key',
  'credential',
]);

const SENSITIVE_QUERY_SUFFIXES = [
  '_token',
  '_secret',
  '_password',
  '_passwd',
  '_key',
  '_apikey',
  '_auth',
  '_sig',
];

const NON_INPUT_TRIGGER_ROLES = new Set([
  'button',
  'link',
  'a',
  'heading',
  'tab',
  'menuitem',
  'navigation',
  'img',
]);

const LANDMARK_ROLES = new Set([
  'dialog',
  'alertdialog',
  'navigation',
  'main',
  'form',
  'region',
  'complementary',
  'banner',
  'contentinfo',
  'table',
  'tabpanel',
  'search',
]);

const ALLOWED_NAV_KEYS = new Set(['Enter', 'Escape', 'Tab']);

const RE_SSN = /\b\d{3}-\d{2}-\d{4}\b/g;
const RE_CARD_CANDIDATE = /(?:^|[^0-9A-Za-z])((?:\d[ -]?){13,19})(?:$|[^0-9A-Za-z])/g;
const RE_BEARER_TOKEN = /\b(?:Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}/gi;
const RE_PROVIDER_SECRET = /\b(?:sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})\b/g;
const RE_RAW_USERINFO = /([a-zA-Z][a-zA-Z0-9+.-]*:\/\/)([^/\s:@]+):([^/\s@]+)@/g;

function clamp(value: string, maxLen: number): string {
  const cleaned = value.replace(/\s+/g, ' ').trim();
  return cleaned.length > maxLen ? cleaned.slice(0, maxLen) : cleaned;
}

function normalizeFieldHaystack(input: string): string {
  return input
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[_\-./]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

function passesLuhn(digits: string): boolean {
  if (digits.length < 13 || digits.length > 19) return false;
  let sum = 0;
  let alt = false;
  for (let i = digits.length - 1; i >= 0; i--) {
    const d = digits.charCodeAt(i) - 48;
    if (d < 0 || d > 9) return false;
    let v = d;
    if (alt) {
      v *= 2;
      if (v > 9) v -= 9;
    }
    sum += v;
    alt = !alt;
  }
  return sum % 10 === 0;
}

function containsLuhnCard(value: string): boolean {
  RE_CARD_CANDIDATE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = RE_CARD_CANDIDATE.exec(value)) !== null) {
    const digits = match[1].replace(/\D/g, '');
    if (passesLuhn(digits)) {
      return true;
    }
  }
  return false;
}

function scrubLuhnCards(value: string): string {
  if (!containsLuhnCard(value)) return value;
  RE_CARD_CANDIDATE.lastIndex = 0;
  return value.replace(RE_CARD_CANDIDATE, (full, candidate: string) => {
    const digits = candidate.replace(/\D/g, '');
    if (!passesLuhn(digits)) return full;
    return full.replace(candidate, REDACTED_PLACEHOLDER);
  });
}

export function looksLikeSecretValue(value: string): boolean {
  if (!value) return false;
  RE_SSN.lastIndex = 0;
  if (RE_SSN.test(value)) return true;
  RE_BEARER_TOKEN.lastIndex = 0;
  if (RE_BEARER_TOKEN.test(value)) return true;
  RE_PROVIDER_SECRET.lastIndex = 0;
  if (RE_PROVIDER_SECRET.test(value)) return true;
  if (containsLuhnCard(value)) return true;
  return false;
}

export function scrubTeachText(value: string): string {
  if (!value) return '';
  let out = value;
  out = out.replace(RE_BEARER_TOKEN, `Bearer ${REDACTED_PLACEHOLDER}`);
  out = out.replace(RE_PROVIDER_SECRET, REDACTED_PLACEHOLDER);
  out = out.replace(RE_SSN, REDACTED_PLACEHOLDER);
  out = scrubLuhnCards(out);
  return out;
}

function isSensitiveQueryParam(name: string): boolean {
  const lower = name.trim().toLowerCase();
  if (SENSITIVE_QUERY_PARAMS.has(lower)) return true;
  return SENSITIVE_QUERY_SUFFIXES.some((sfx) => lower.endsWith(sfx));
}

function redactQueryString(raw: string): string {
  const parts = raw.split('&');
  let changed = false;
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i];
    if (!part) continue;
    const eq = part.indexOf('=');
    const key = eq === -1 ? part : part.slice(0, eq);
    const val = eq === -1 ? '' : part.slice(eq + 1);
    let decodedKey = key;
    try {
      decodedKey = decodeURIComponent(key.replace(/\+/g, ' '));
    } catch {
      // Keep raw key when malformed.
    }
    if (isSensitiveQueryParam(decodedKey)) {
      parts[i] = eq === -1 ? key : `${key}=${REDACTED_PLACEHOLDER}`;
      changed = true;
      continue;
    }
    if (eq !== -1 && val) {
      let decodedVal = val;
      try {
        decodedVal = decodeURIComponent(val.replace(/\+/g, ' '));
      } catch {
        // Keep raw value when malformed.
      }
      if (looksLikeSecretValue(decodedVal)) {
        parts[i] = `${key}=${REDACTED_PLACEHOLDER}`;
        changed = true;
      }
    }
  }
  return changed ? parts.join('&') : raw;
}

/**
 * Strips embedded URL credentials and redacts sensitive query/fragment parameters
 * matching Go `internal/teach/recorder.Redactor.RedactURL`.
 */
export function redactTeachUrl(rawUrl: string): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    const hadCreds = parsed.username !== '' || parsed.password !== '';
    parsed.username = '';
    parsed.password = '';
    const query = parsed.search ? redactQueryString(parsed.search.slice(1)) : '';
    let hash = parsed.hash ? parsed.hash.slice(1) : '';
    if (hash) {
      hash = hash.includes('=') ? redactQueryString(hash) : scrubTeachText(hash);
    }
    let result = `${parsed.protocol}//${hadCreds ? `${REDACTED_PLACEHOLDER}@` : ''}${parsed.host}${parsed.pathname}`;
    if (query) result += `?${query}`;
    if (hash) result += `#${hash}`;
    return clamp(scrubTeachText(result), MAX_EVENT_URL_LEN);
  } catch {
    const scrubbed = trimmed.replace(RE_RAW_USERINFO, `$1${REDACTED_PLACEHOLDER}@`);
    return clamp(scrubTeachText(scrubbed), MAX_EVENT_URL_LEN);
  }
}

export function isSensitiveTeachTarget(
  target?: TeachRecorderTarget,
  meta?: TeachFieldMeta,
): boolean {
  if (meta?.input_type && meta.input_type.trim().toLowerCase() === 'password') {
    return true;
  }
  if (meta?.autocomplete) {
    for (const tok of meta.autocomplete.toLowerCase().split(/\s+/)) {
      if (SENSITIVE_AUTOCOMPLETE_TOKENS.has(tok)) return true;
    }
  }
  if (target?.role && NON_INPUT_TRIGGER_ROLES.has(target.role.trim().toLowerCase())) {
    return false;
  }
  const parts: string[] = [];
  if (target) {
    parts.push(target.name, target.label ?? '', target.test_id ?? '', target.css ?? '');
  }
  if (meta) {
    parts.push(
      meta.name ?? '',
      meta.id ?? '',
      meta.autocomplete ?? '',
      meta.placeholder ?? '',
      meta.aria_label ?? '',
    );
  }
  const haystack = normalizeFieldHaystack(parts.join(' '));
  return haystack.length > 0 && SENSITIVE_FIELD_RE.test(haystack);
}

/**
 * Defense-in-depth event redaction matching Go `internal/teach/recorder.Redactor.RedactEvent`.
 */
export function redactTeachEvent(
  ev: TeachRecorderEvent,
  meta?: TeachFieldMeta,
): TeachRecorderEvent {
  const out: TeachRecorderEvent = {
    at: ev.at,
    kind: ev.kind,
  };
  if (ev.url) {
    out.url = redactTeachUrl(ev.url);
  }
  if (ev.target) {
    const target: TeachRecorderTarget = {
      role: clamp(ev.target.role, 64),
      name: clamp(scrubTeachText(ev.target.name), MAX_TARGET_NAME_LEN),
    };
    if (ev.target.text) {
      const cleaned = clamp(scrubTeachText(ev.target.text), MAX_TARGET_TEXT_LEN);
      if (cleaned) target.text = cleaned;
    }
    if (ev.target.test_id) {
      const cleaned = clamp(scrubTeachText(ev.target.test_id), MAX_TARGET_TEST_ID_LEN);
      if (cleaned) target.test_id = cleaned;
    }
    if (ev.target.css) {
      const cleaned = clamp(scrubTeachText(ev.target.css), MAX_TARGET_CSS_LEN);
      if (cleaned) target.css = cleaned;
    }
    if (ev.target.ancestors && ev.target.ancestors.length > 0) {
      const cleanedAncestors = ev.target.ancestors
        .slice(0, MAX_TARGET_ANCESTORS)
        .map((a) => clamp(scrubTeachText(a), MAX_TARGET_NAME_LEN))
        .filter((a) => a.length > 0);
      if (cleanedAncestors.length > 0) {
        target.ancestors = cleanedAncestors;
      }
    }
    if (ev.target.label) {
      const cleaned = clamp(scrubTeachText(ev.target.label), MAX_TARGET_LABEL_LEN);
      if (cleaned) target.label = cleaned;
    }
    out.target = target;
  }

  const sensitive =
    Boolean(ev.sensitive) ||
    isSensitiveTeachTarget(out.target, meta) ||
    Boolean(ev.value && looksLikeSecretValue(ev.value));

  if (sensitive) {
    out.sensitive = true;
    // Value and Frame are omitted when sensitive (matching Go `omitempty` + `Value = ""`).
    if (
      out.target &&
      !NON_INPUT_TRIGGER_ROLES.has(out.target.role.trim().toLowerCase())
    ) {
      delete out.target.text;
      const safeMetaAria = meta?.aria_label
        ? clamp(scrubTeachText(meta.aria_label), MAX_TARGET_NAME_LEN)
        : '';
      const safeMetaPlaceholder = meta?.placeholder
        ? clamp(scrubTeachText(meta.placeholder), MAX_TARGET_NAME_LEN)
        : '';
      const safeFallback =
        out.target.label || safeMetaAria || safeMetaPlaceholder || '';
      const rawName = ev.target?.name ?? '';
      const nameLeaksSecret =
        looksLikeSecretValue(rawName) ||
        looksLikeSecretValue(out.target.name) ||
        Boolean(
          ev.value &&
            ev.value.length > 0 &&
            (rawName.includes(ev.value) || out.target.name.includes(ev.value)),
        );
      if (nameLeaksSecret) {
        out.target.name = safeFallback;
      } else if (
        meta !== undefined &&
        !out.target.label &&
        !safeMetaAria &&
        !safeMetaPlaceholder
      ) {
        out.target.name = '';
      } else if (!out.target.name && safeFallback) {
        out.target.name = safeFallback;
      }
    }
    if (ev.kind === 'key' && ev.key && ALLOWED_NAV_KEYS.has(ev.key)) {
      out.key = ev.key;
    }
  } else {
    if (ev.value !== undefined && ev.value !== '') {
      out.value = clamp(scrubTeachText(ev.value), MAX_EVENT_VALUE_LEN);
    }
    if (ev.key) {
      out.key = clamp(ev.key, MAX_EVENT_KEY_LEN);
    }
    if (ev.frame) {
      out.frame = ev.frame;
    }
  }

  if (ev.note) {
    const cleanedNote = clamp(scrubTeachText(ev.note), MAX_EVENT_NOTE_LEN);
    if (cleanedNote) out.note = cleanedNote;
  }
  if (typeof ev.x === 'number' && ev.x !== 0) out.x = Math.round(ev.x);
  if (typeof ev.y === 'number' && ev.y !== 0) out.y = Math.round(ev.y);

  return out;
}

function inferTeachRole(el: Element): string {
  const explicit = el.getAttribute('role')?.trim().toLowerCase();
  if (explicit) return explicit;
  const tag = el.tagName.toLowerCase();
  if (tag === 'button') return 'button';
  if (tag === 'a' && el.hasAttribute('href')) return 'link';
  if (tag === 'select') return 'combobox';
  if (tag === 'textarea') return 'textbox';
  if (tag === 'input') {
    const type = (el.getAttribute('type') ?? 'text').toLowerCase();
    if (type === 'submit' || type === 'button' || type === 'reset') return 'button';
    if (type === 'checkbox') return 'checkbox';
    if (type === 'radio') return 'radio';
    if (type === 'search') return 'searchbox';
    return 'textbox';
  }
  if (/^h[1-6]$/.test(tag)) return 'heading';
  if (tag === 'nav') return 'navigation';
  if (tag === 'main') return 'main';
  if (tag === 'form') return 'form';
  if (tag === 'dialog') return 'dialog';
  return tag;
}

function getLabelTextForElement(el: Element, doc: Document): string {
  const id = el.getAttribute('id');
  if (id) {
    const label = doc.querySelector(`label[for="${id.replace(/"/g, '\\"')}"]`);
    if (label?.textContent) {
      const text = clamp(label.textContent, 120);
      if (text) return text;
    }
  }
  const parentLabel = el.closest('label');
  if (parentLabel) {
    const clone = parentLabel.cloneNode(true) as Element;
    clone.querySelectorAll('input,textarea,select').forEach((n) => n.remove());
    const text = clamp(clone.textContent ?? '', 120);
    if (text) return text;
  }
  return '';
}

function getAccessibleNameForElement(el: Element, doc: Document, labelText: string): string {
  const ariaLabel = el.getAttribute('aria-label')?.trim();
  if (ariaLabel) return clamp(ariaLabel, MAX_TARGET_NAME_LEN);
  const labelledBy = el.getAttribute('aria-labelledby')?.trim();
  if (labelledBy) {
    const text = labelledBy
      .split(/\s+/)
      .map((id) => doc.getElementById(id)?.textContent?.trim() ?? '')
      .filter(Boolean)
      .join(' ');
    if (text) return clamp(text, MAX_TARGET_NAME_LEN);
  }
  if (labelText) return clamp(labelText, MAX_TARGET_NAME_LEN);
  const placeholder = el.getAttribute('placeholder')?.trim();
  if (placeholder) return clamp(placeholder, MAX_TARGET_NAME_LEN);
  const title = el.getAttribute('title')?.trim();
  if (title) return clamp(title, MAX_TARGET_NAME_LEN);
  if (!isFormControl(el) && !isSensitiveElement(el, doc)) {
    const textContent = clamp(el.textContent ?? '', MAX_TARGET_NAME_LEN);
    if (textContent) return textContent;
  }
  return clamp(el.getAttribute('name') ?? '', MAX_TARGET_NAME_LEN);
}

function buildUniqueCssSelector(el: Element): string {
  const id = el.getAttribute('id')?.trim();
  if (id) return `#${id}`;
  const testId = el.getAttribute('data-testid')?.trim();
  if (testId) return `[data-testid="${testId}"]`;
  const tag = el.tagName.toLowerCase();
  const name = el.getAttribute('name')?.trim();
  if (name) return `${tag}[name="${name}"]`;
  return tag;
}

function collectLandmarkAncestors(el: Element, doc: Document): string[] {
  const ancestors: string[] = [];
  let cur = el.parentElement;
  while (cur && ancestors.length < MAX_TARGET_ANCESTORS) {
    const role = inferTeachRole(cur);
    if (LANDMARK_ROLES.has(role)) {
      const aria = cur.getAttribute('aria-label')?.trim();
      const labelledBy = cur.getAttribute('aria-labelledby')?.trim();
      let name = aria ?? '';
      if (!name && labelledBy) {
        name = labelledBy
          .split(/\s+/)
          .map((id) => doc.getElementById(id)?.textContent?.trim() ?? '')
          .filter(Boolean)
          .join(' ');
      }
      ancestors.push(name ? `${role} '${clamp(name, 80)}'` : role);
    }
    cur = cur.parentElement;
  }
  return ancestors;
}

/**
 * Extracts a best-first `TeachRecorderTarget` from a live DOM element,
 * matching `internal/teach/recorder/recorder.js`.
 */
export function buildTargetDescriptor(el: Element, doc: Document): TeachRecorderTarget {
  const role = inferTeachRole(el);
  const label = getLabelTextForElement(el, doc);
  const name = getAccessibleNameForElement(el, doc, label);
  const testId =
    el.getAttribute('data-testid')?.trim() ||
    el.getAttribute('data-test-id')?.trim() ||
    el.getAttribute('data-cy')?.trim() ||
    undefined;
  const css = buildUniqueCssSelector(el);
  const ancestors = collectLandmarkAncestors(el, doc);
  const rawText =
    isFormControl(el) || isSensitiveElement(el, doc)
      ? ''
      : clamp(el.textContent ?? '', MAX_TARGET_TEXT_LEN);

  const target: TeachRecorderTarget = { role, name };
  if (rawText && rawText !== name) {
    target.text = rawText;
  }
  if (testId) target.test_id = testId;
  if (css) target.css = css;
  if (ancestors.length > 0) target.ancestors = ancestors;
  if (label) target.label = label;
  return target;
}

function isFormControl(el: Element): boolean {
  const tag = el.tagName.toLowerCase();
  if (tag === 'input' || tag === 'textarea' || tag === 'select') {
    return true;
  }
  if ((el as HTMLElement).isContentEditable === true) {
    return true;
  }
  const role = (el.getAttribute('role') ?? '').trim().toLowerCase();
  return (
    role === 'textbox' ||
    role === 'searchbox' ||
    role === 'combobox' ||
    role === 'listbox' ||
    role === 'spinbutton'
  );
}

function extractFieldMeta(el: Element): TeachFieldMeta {
  return {
    input_type: el.getAttribute('type') ?? undefined,
    name: el.getAttribute('name') ?? undefined,
    id: el.getAttribute('id') ?? undefined,
    autocomplete: el.getAttribute('autocomplete') ?? undefined,
    placeholder: el.getAttribute('placeholder') ?? undefined,
    aria_label: el.getAttribute('aria-label') ?? undefined,
  };
}

/**
 * Serializes `TeachRecorderEvent[]` to newline-delimited JSON matching
 * Go `internal/teach/recorder.WriteEventsJSONL` byte-for-byte.
 */
export function serializeEventsJsonl(events: readonly TeachRecorderEvent[]): string {
  return events
    .map((ev) => {
      const cleaned = redactTeachEvent(ev);
      if (cleaned.sensitive) {
        delete cleaned.value;
      }
      return JSON.stringify(cleaned);
    })
    .join('\n')
    .concat(events.length > 0 ? '\n' : '');
}

/**
 * Converts canonical `TeachRecorderEvent[]` into the summary array accepted
 * directly by Cloud API `POST /api/v1/teach/sessions/{sessionId}/stop`.
 */
export function toCloudStopEvents(
  events: readonly TeachRecorderEvent[],
): CloudStopTeachEvent[] {
  return events.map((ev) => {
    const cleaned = redactTeachEvent(ev);
    const out: CloudStopTeachEvent = {
      kind: cleaned.kind,
      timestamp: cleaned.at,
    };
    if (cleaned.url) out.url = cleaned.url;
    if (cleaned.target?.name) out.target = cleaned.target.name;
    if (cleaned.target?.css) out.selector = cleaned.target.css;
    if (cleaned.target?.label) out.label = cleaned.target.label;
    if (!cleaned.sensitive && cleaned.value) out.text_hint = cleaned.value;
    else if (cleaned.note) out.text_hint = cleaned.note;
    return out;
  });
}

export interface NormalizedReplayFinder {
  role?: string;
  name?: string;
  test_id?: string;
  label?: string;
  text?: string;
  css?: string;
}

export interface NormalizedReplayStep {
  id: string;
  do: 'click' | 'type' | 'select' | 'press' | 'navigate';
  find?: NormalizedReplayFinder[];
  value?: string;
  key?: string;
  url?: string;
  expect?: {
    url_contains: string;
    within_ms: number;
  };
}

export interface NormalizedReplayPlan {
  version: 1;
  start_url: string;
  steps: NormalizedReplayStep[];
}

function slugifyStepId(prefix: string, label: string, used: Set<string>): string {
  const slug = label
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 36);
  const base = slug ? `${prefix}-${slug}` : prefix;
  if (!used.has(base)) {
    used.add(base);
    return base;
  }
  let n = 2;
  while (used.has(`${base}-${n}`)) n++;
  const unique = `${base}-${n}`;
  used.add(unique);
  return unique;
}

function sameTargetKey(a?: TeachRecorderTarget, b?: TeachRecorderTarget): boolean {
  if (!a || !b) return false;
  if (a.test_id && b.test_id) return a.test_id === b.test_id;
  if (a.css && b.css) return a.css === b.css;
  return a.role === b.role && a.name === b.name;
}

function buildBestFirstFinders(target?: TeachRecorderTarget): NormalizedReplayFinder[] {
  if (!target) return [];
  const finders: NormalizedReplayFinder[] = [];
  if (target.role && target.name) {
    finders.push({ role: target.role, name: target.name });
  }
  if (target.test_id) {
    finders.push({ test_id: target.test_id });
  }
  if (target.label && target.label !== target.name) {
    finders.push({ label: target.label });
  }
  if (target.text && target.text !== target.name) {
    finders.push({ text: target.text });
  }
  if (target.css) {
    finders.push({ css: target.css });
  }
  return finders;
}

function yamlScalar(value: string): string {
  if (
    value === '' ||
    /^[\s#&*!|>'"%@`?-]/.test(value) ||
    /:(?:\s|$)|[\n\r]/.test(value) ||
    /^(true|false|null|yes|no)$/i.test(value)
  ) {
    return `'${value.replace(/'/g, "''")}'`;
  }
  return value;
}

/**
 * Deterministic Pass-1 normalizer mirroring `internal/teach/compile/normalize.go`
 * so the extension can validate & preview the exact `replay.yaml` shape locally
 * before server-side compilation.
 */
export function normalizeEventsToReplay(
  rawEvents: readonly TeachRecorderEvent[],
  fallbackStartUrl = '',
): { plan: NormalizedReplayPlan; yaml: string } {
  const cleaned = rawEvents.map((ev) => redactTeachEvent(ev));
  const startUrl =
    cleaned.find((ev) => ev.url)?.url ??
    (fallbackStartUrl ? redactTeachUrl(fallbackStartUrl) : '');

  const filtered: TeachRecorderEvent[] = [];
  for (let i = 0; i < cleaned.length; i++) {
    const ev = cleaned[i];
    if (ev.sensitive) continue;
    // Collapse accidental duplicate bounce click within 400ms on same target.
    if (ev.kind === 'click' && filtered.length > 0) {
      const prev = filtered[filtered.length - 1];
      if (
        prev.kind === 'click' &&
        sameTargetKey(prev.target, ev.target) &&
        Math.abs(Date.parse(ev.at) - Date.parse(prev.at)) <= DEFAULT_DUPLICATE_CLICK_WINDOW_MS
      ) {
        continue;
      }
    }
    // Merge incremental inputs into the same target.
    if (ev.kind === 'input' && filtered.length > 0) {
      const prev = filtered[filtered.length - 1];
      if (prev.kind === 'input' && sameTargetKey(prev.target, ev.target)) {
        filtered[filtered.length - 1] = {
          ...prev,
          at: ev.at,
          value: ev.value,
        };
        continue;
      }
    }
    filtered.push(ev);
  }

  // Drop focus clicks immediately preceding an input on the same target.
  const compacted: TeachRecorderEvent[] = [];
  for (let i = 0; i < filtered.length; i++) {
    const ev = filtered[i];
    const next = filtered[i + 1];
    if (
      ev.kind === 'click' &&
      next &&
      next.kind === 'input' &&
      sameTargetKey(ev.target, next.target)
    ) {
      continue;
    }
    compacted.push(ev);
  }

  const usedIds = new Set<string>();
  const steps: NormalizedReplayStep[] = [];
  for (let i = 0; i < compacted.length; i++) {
    const ev = compacted[i];
    if (ev.kind === 'click' && ev.target) {
      const step: NormalizedReplayStep = {
        id: slugifyStepId('click', ev.target.name || ev.target.role, usedIds),
        do: 'click',
        find: buildBestFirstFinders(ev.target),
      };
      // Attach url_contains expectation when immediately followed by navigate to a new path.
      const next = compacted[i + 1];
      if (next?.kind === 'navigate' && next.url && next.url !== ev.url) {
        try {
          const nextParsed = new URL(next.url);
          if (nextParsed.pathname && nextParsed.pathname !== '/') {
            step.expect = {
              url_contains: nextParsed.pathname,
              within_ms: DEFAULT_EXPECT_WITHIN_MS,
            };
          }
        } catch {
          // Skip malformed URL expectation.
        }
      }
      steps.push(step);
    } else if (ev.kind === 'input' && ev.target) {
      steps.push({
        id: slugifyStepId('type', ev.target.name || ev.target.label || 'field', usedIds),
        do: 'type',
        find: buildBestFirstFinders(ev.target),
        value: ev.value ?? '',
      });
    } else if (ev.kind === 'select' && ev.target) {
      steps.push({
        id: slugifyStepId('select', ev.target.name || ev.target.label || 'field', usedIds),
        do: 'select',
        find: buildBestFirstFinders(ev.target),
        value: ev.value ?? '',
      });
    } else if (ev.kind === 'key' && ev.key) {
      steps.push({
        id: slugifyStepId('press', ev.key, usedIds),
        do: 'press',
        ...(ev.target ? { find: buildBestFirstFinders(ev.target) } : {}),
        key: ev.key,
      });
    }
  }

  const lines: string[] = [
    'version: 1',
    `start_url: ${yamlScalar(startUrl)}`,
    'steps:',
  ];
  for (const step of steps) {
    lines.push(`  - id: ${yamlScalar(step.id)}`);
    lines.push(`    do: ${step.do}`);
    if (step.find && step.find.length > 0) {
      lines.push('    find:');
      for (const finder of step.find) {
        if (finder.role !== undefined && finder.name !== undefined) {
          lines.push(`      - role: ${yamlScalar(finder.role)}`);
          lines.push(`        name: ${yamlScalar(finder.name)}`);
        } else if (finder.test_id !== undefined) {
          lines.push(`      - test_id: ${yamlScalar(finder.test_id)}`);
        } else if (finder.label !== undefined) {
          lines.push(`      - label: ${yamlScalar(finder.label)}`);
        } else if (finder.text !== undefined) {
          lines.push(`      - text: ${yamlScalar(finder.text)}`);
        } else if (finder.css !== undefined) {
          lines.push(`      - css: ${yamlScalar(finder.css)}`);
        }
      }
    }
    if (step.value !== undefined) {
      lines.push(`    value: ${yamlScalar(step.value)}`);
    }
    if (step.key !== undefined) {
      lines.push(`    key: ${yamlScalar(step.key)}`);
    }
    if (step.expect) {
      lines.push('    expect:');
      lines.push(`      url_contains: ${yamlScalar(step.expect.url_contains)}`);
      lines.push(`      within_ms: ${step.expect.within_ms}`);
    }
  }

  return {
    plan: { version: 1, start_url: startUrl, steps },
    yaml: `${lines.join('\n')}\n`,
  };
}

export type TeachRecorderStatus = 'idle' | 'recording' | 'stopped';

export interface ExtensionTeachRecorderOptions {
  document: Document;
  getUrl: () => string;
  maxDurationMs?: number;
  now?: () => Date;
  accountId?: string;
  botId?: string;
  logger?: ExtrasLogSink;
  onTimeout?: (events: TeachRecorderEvent[]) => void;
}

/**
 * Records a user demonstration directly in the person's browser tab using the
 * exact Go `internal/teach/recorder.Event` schema, with Protected Input mode,
 * non-overridable blocklist enforcement, and the 10-minute hard cap.
 */
export class ExtensionTeachRecorder {
  private readonly doc: Document;
  private readonly getUrl: () => string;
  private readonly maxDurationMs: number;
  private readonly now: () => Date;
  private readonly accountId: string;
  private readonly botId: string;
  private readonly logger?: ExtrasLogSink;
  private readonly onTimeout?: (events: TeachRecorderEvent[]) => void;

  private status: TeachRecorderStatus = 'idle';
  private protectedMode = false;
  private protectedElements = new WeakSet<Element>();
  private events: TeachRecorderEvent[] = [];
  private startedAtMs = 0;
  private timeoutHandle: ReturnType<typeof setTimeout> | null = null;
  private detachListeners: (() => void) | null = null;

  constructor(options: ExtensionTeachRecorderOptions) {
    this.doc = options.document;
    this.getUrl = options.getUrl;
    this.maxDurationMs = Math.min(
      Math.max(1000, options.maxDurationMs ?? TEACH_MAX_DURATION_MS),
      TEACH_MAX_DURATION_MS,
    );
    this.now = options.now ?? (() => new Date());
    this.accountId = options.accountId ?? '';
    this.botId = options.botId ?? '';
    this.logger = options.logger;
    this.onTimeout = options.onTimeout;
  }

  getStatus(): TeachRecorderStatus {
    return this.status;
  }

  isProtectedMode(): boolean {
    return this.protectedMode;
  }

  setProtectedMode(enabled: boolean): void {
    this.protectedMode = enabled;
  }

  getEvents(): TeachRecorderEvent[] {
    return this.events.map((ev) => ({
      ...ev,
      ...(ev.target
        ? {
            target: {
              ...ev.target,
              ...(ev.target.ancestors ? { ancestors: [...ev.target.ancestors] } : {}),
            },
          }
        : {}),
    }));
  }

  start(): { ok: true } | { ok: false; reason: 'blocked_site' | 'already_recording'; message: string } {
    if (this.status === 'recording') {
      return { ok: false, reason: 'already_recording', message: 'Teach recording is already active.' };
    }
    const url = this.getUrl();
    const blocked = evaluateSiteBlocklist(url);
    if (blocked.blocked) {
      logExtrasEvent(
        {
          outcome: 'teach_blocked',
          level: 'warn',
          accountId: this.accountId,
          botId: this.botId,
          action: 'teach_start',
          errorCode: blocked.reason ?? 'blocked_site',
        },
        this.logger,
      );
      return {
        ok: false,
        reason: 'blocked_site',
        message: blocked.reason ?? 'Teach recording is blocked on this site.',
      };
    }

    this.events = [];
    this.protectedElements = new WeakSet<Element>();
    this.status = 'recording';
    this.startedAtMs = this.now().getTime();
    this.pushEvent({
      at: this.now().toISOString(),
      kind: 'navigate',
      url,
    });

    this.attachDomListeners();
    this.timeoutHandle = setTimeout(() => {
      if (this.status !== 'recording') return;
      const captured = this.stop('timeout');
      this.onTimeout?.(captured);
    }, this.maxDurationMs);

    logExtrasEvent(
      {
        outcome: 'teach_started',
        accountId: this.accountId,
        botId: this.botId,
        action: 'teach_start',
      },
      this.logger,
    );
    return { ok: true };
  }

  stop(reason: 'completed' | 'cancelled' | 'timeout' = 'completed'): TeachRecorderEvent[] {
    if (this.timeoutHandle) {
      clearTimeout(this.timeoutHandle);
      this.timeoutHandle = null;
    }
    if (this.detachListeners) {
      this.detachListeners();
      this.detachListeners = null;
    }
    this.status = 'stopped';
    logExtrasEvent(
      {
        outcome: reason === 'timeout' ? 'teach_timeout' : 'teach_stopped',
        accountId: this.accountId,
        botId: this.botId,
        action: `teach_stop:${reason}`,
      },
      this.logger,
    );
    return this.getEvents();
  }

  addNote(note: string): boolean {
    if (this.status !== 'recording') return false;
    const trimmed = note.trim();
    if (!trimmed) return false;
    this.pushEvent({
      at: this.now().toISOString(),
      kind: 'note',
      url: this.getUrl(),
      note: trimmed,
    });
    return true;
  }

  recordNavigate(url: string): boolean {
    if (this.status !== 'recording') return false;
    if (evaluateSiteBlocklist(url).blocked) {
      this.stop('cancelled');
      return false;
    }
    this.pushEvent({
      at: this.now().toISOString(),
      kind: 'navigate',
      url,
    });
    return true;
  }

  recordDownload(filename: string, url?: string): boolean {
    if (this.status !== 'recording') return false;
    this.pushEvent({
      at: this.now().toISOString(),
      kind: 'download',
      url: url ?? this.getUrl(),
      value: filename,
    });
    return true;
  }

  serializeJsonl(): string {
    return serializeEventsJsonl(this.events);
  }

  private pushEvent(event: TeachRecorderEvent, meta?: TeachFieldMeta): void {
    if (this.status !== 'recording') return;
    if (this.now().getTime() - this.startedAtMs > this.maxDurationMs) {
      this.stop('timeout');
      return;
    }
    const url = event.url ?? this.getUrl();
    if (url && evaluateSiteBlocklist(url).blocked) {
      return;
    }
    this.events.push(redactTeachEvent({ ...event, url }, meta));
  }

  private isProtectedElement(el: Element): boolean {
    let cur: Element | null = el;
    while (cur) {
      if (this.protectedElements.has(cur)) return true;
      cur = cur.parentElement;
    }
    return false;
  }

  private attachDomListeners(): void {
    const onFocusIn = (event: Event) => {
      if (this.status !== 'recording' || !this.protectedMode) return;
      const el = event.target instanceof Element ? event.target : null;
      if (el) {
        this.protectedElements.add(el);
      }
    };

    const onClick = (event: Event) => {
      if (this.status !== 'recording') return;
      const targetEl = event.target instanceof Element ? event.target : null;
      if (!targetEl) return;
      const interactive =
        targetEl.closest(
          'button, a[href], [role="button"], [role="link"], input, select, textarea, [contenteditable="true"], [role="textbox"]',
        ) ?? targetEl;
      if (this.protectedMode) {
        this.protectedElements.add(targetEl);
        this.protectedElements.add(interactive);
        return;
      }
      const mouseEv = event as MouseEvent;
      this.pushEvent(
        {
          at: this.now().toISOString(),
          kind: 'click',
          url: this.getUrl(),
          target: buildTargetDescriptor(interactive, this.doc),
          ...(typeof mouseEv.clientX === 'number' && mouseEv.clientX !== 0
            ? { x: Math.round(mouseEv.clientX) }
            : {}),
          ...(typeof mouseEv.clientY === 'number' && mouseEv.clientY !== 0
            ? { y: Math.round(mouseEv.clientY) }
            : {}),
        },
        extractFieldMeta(interactive),
      );
    };

    const onInput = (event: Event) => {
      if (this.status !== 'recording') return;
      const el = event.target instanceof Element ? event.target : null;
      if (!el) return;
      if (this.protectedMode) {
        this.protectedElements.add(el);
        return;
      }
      const tag = el.tagName.toLowerCase();
      const isEditable =
        tag === 'input' ||
        tag === 'textarea' ||
        (el as HTMLElement).isContentEditable === true;
      if (!isEditable) return;
      const sensitive =
        this.isProtectedElement(el) || isSensitiveElement(el, this.doc);
      const rawValue =
        tag === 'input' || tag === 'textarea'
          ? (el as HTMLInputElement | HTMLTextAreaElement).value
          : (el.textContent ?? '');
      this.pushEvent(
        {
          at: this.now().toISOString(),
          kind: 'input',
          url: this.getUrl(),
          target: buildTargetDescriptor(el, this.doc),
          sensitive,
          value: sensitive ? '' : rawValue,
        },
        extractFieldMeta(el),
      );
    };

    const onChange = (event: Event) => {
      if (this.status !== 'recording') return;
      const el = event.target instanceof Element ? event.target : null;
      if (!el) return;
      if (this.protectedMode) {
        this.protectedElements.add(el);
        return;
      }
      if (el.tagName.toLowerCase() !== 'select') return;
      const selectEl = el as HTMLSelectElement;
      const sensitive =
        this.isProtectedElement(el) || isSensitiveElement(el, this.doc);
      const selected =
        selectEl.options[selectEl.selectedIndex]?.textContent?.trim() ||
        selectEl.value;
      this.pushEvent(
        {
          at: this.now().toISOString(),
          kind: 'select',
          url: this.getUrl(),
          target: buildTargetDescriptor(el, this.doc),
          sensitive,
          value: sensitive ? '' : selected,
        },
        extractFieldMeta(el),
      );
    };

    const onKeyDown = (event: Event) => {
      if (this.status !== 'recording') return;
      const el = event.target instanceof Element ? event.target : null;
      if (this.protectedMode) {
        if (el) this.protectedElements.add(el);
        return;
      }
      const keyEv = event as KeyboardEvent;
      if (!ALLOWED_NAV_KEYS.has(keyEv.key)) return;
      const sensitive = el
        ? this.isProtectedElement(el) || isSensitiveElement(el, this.doc)
        : false;
      this.pushEvent(
        {
          at: this.now().toISOString(),
          kind: 'key',
          url: this.getUrl(),
          ...(el ? { target: buildTargetDescriptor(el, this.doc) } : {}),
          key: keyEv.key,
          sensitive,
        },
        el ? extractFieldMeta(el) : undefined,
      );
    };

    this.doc.addEventListener('focusin', onFocusIn, true);
    this.doc.addEventListener('click', onClick, true);
    this.doc.addEventListener('input', onInput, true);
    this.doc.addEventListener('change', onChange, true);
    this.doc.addEventListener('keydown', onKeyDown, true);

    this.detachListeners = () => {
      this.doc.removeEventListener('focusin', onFocusIn, true);
      this.doc.removeEventListener('click', onClick, true);
      this.doc.removeEventListener('input', onInput, true);
      this.doc.removeEventListener('change', onChange, true);
      this.doc.removeEventListener('keydown', onKeyDown, true);
    };
  }
}

export interface TeachStartParams {
  botId: string;
  goal: string;
  startUrl?: string;
  maxDurationSeconds?: number;
  deviceId?: string;
  accountId?: string;
}

export interface TeachStopParams {
  sessionId: string;
  events: TeachRecorderEvent[];
  eventsRef?: string;
  reason?: 'completed' | 'cancelled' | 'timeout';
  compile?: boolean;
  accountId?: string;
  botId?: string;
}

export interface TeachSaveParams {
  sessionId: string;
  name: string;
  description?: string;
  skillMd?: string;
  replayYaml?: string;
  enabled?: boolean;
  scope?: 'bot' | 'account';
  deviceId?: string;
  accountId?: string;
  botId?: string;
}

/**
 * Sanitizes a `start_url` for `POST /api/v1/bots/{botId}/teach/sessions`.
 * Unlike `redactTeachUrl` (which leaves `[REDACTED]@` in audit logs), backend
 * `validateHTTPURL` rejects any URL with non-nil `u.User`, so embedded
 * credentials and fragments are stripped cleanly here.
 */
export function sanitizeTeachStartUrl(rawUrl: string): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    parsed.username = '';
    parsed.password = '';
    parsed.hash = '';
    const query = parsed.search ? redactQueryString(parsed.search.slice(1)) : '';
    let result = `${parsed.protocol}//${parsed.host}${parsed.pathname}`;
    if (query) result += `?${query}`;
    return clamp(scrubTeachText(result), MAX_EVENT_URL_LEN);
  } catch {
    return clamp(
      scrubTeachText(
        trimmed
          .split('#')[0]!
          .replace(/([a-zA-Z][a-zA-Z0-9+.-]*:\/\/)([^/\s:@?#]+):([^/\s@?#]+)@/g, '$1'),
      ),
      MAX_EVENT_URL_LEN,
    );
  }
}

export interface ExtensionTeachClientOptions {
  api: ExtensionApiClient;
  logger?: ExtrasLogSink;
}

/**
 * Coordinates the extension Teach lifecycle against the HUGO API
 * (`startTeachSession`, `stopTeachSession`, `getTeachDraft`, `saveTeachDraft`)
 * using generated OpenAPI types only.
 */
export class ExtensionTeachClient {
  private readonly api: ExtensionApiClient;
  private readonly logger?: ExtrasLogSink;

  constructor(options: ExtensionTeachClientOptions) {
    this.api = options.api;
    this.logger = options.logger;
  }

  async startSession(params: TeachStartParams): Promise<TeachSession> {
    if (params.startUrl) {
      const blocked = evaluateSiteBlocklist(params.startUrl);
      if (blocked.blocked) {
        logExtrasEvent(
          {
            outcome: 'teach_blocked',
            level: 'warn',
            accountId: params.accountId,
            botId: params.botId,
            action: 'startTeachSession',
            errorCode: blocked.reason ?? 'blocked_site',
          },
          this.logger,
        );
        throw new Error(blocked.reason ?? 'Teach recording is blocked on this site.');
      }
    }

    const body: Record<string, unknown> = {
      goal: params.goal.trim(),
      target_mode: 'extension',
      max_duration_seconds: Math.min(
        Math.max(1, params.maxDurationSeconds ?? TEACH_MAX_DURATION_SECONDS),
        TEACH_MAX_DURATION_SECONDS,
      ),
    };
    if (params.startUrl) body.start_url = sanitizeTeachStartUrl(params.startUrl);
    if (params.deviceId) body.device_id = params.deviceId;

    const res = await this.api.request<TeachSession>({
      method: 'POST',
      path: `/api/v1/bots/${encodeURIComponent(params.botId)}/teach/sessions`,
      body,
      idempotencyKey: generateIdempotencyKey('ext-teach-start'),
    });
    if (!res.ok) {
      throw new Error(res.message);
    }
    logExtrasEvent(
      {
        outcome: 'teach_started',
        accountId: params.accountId,
        botId: params.botId,
        action: 'startTeachSession',
      },
      this.logger,
    );
    return res.data;
  }

  async stopSession(params: TeachStopParams): Promise<TeachSession> {
    const body: Record<string, unknown> = {
      reason: params.reason ?? 'completed',
      compile: params.compile ?? true,
      events: toCloudStopEvents(params.events),
      recorder_events_jsonl: serializeEventsJsonl(params.events),
    };
    if (params.eventsRef) {
      body.events_ref = params.eventsRef;
    }

    const res = await this.api.request<TeachSession>({
      method: 'POST',
      path: `/api/v1/teach/sessions/${encodeURIComponent(params.sessionId)}/stop`,
      body,
      idempotencyKey: generateIdempotencyKey('ext-teach-stop'),
    });
    if (!res.ok) {
      throw new Error(res.message);
    }
    logExtrasEvent(
      {
        outcome: params.reason === 'timeout' ? 'teach_timeout' : 'teach_stopped',
        accountId: params.accountId,
        botId: params.botId,
        action: 'stopTeachSession',
      },
      this.logger,
    );
    return res.data;
  }

  async getDraft(sessionId: string): Promise<TeachSession> {
    const res = await this.api.request<TeachSession>({
      method: 'GET',
      path: `/api/v1/teach/sessions/${encodeURIComponent(sessionId)}/draft`,
    });
    if (!res.ok) {
      throw new Error(res.message);
    }
    return res.data;
  }

  async saveDraft(params: TeachSaveParams): Promise<TeachSession> {
    const body: Record<string, unknown> = {
      name: params.name.trim(),
      enabled: params.enabled ?? true,
      scope: params.scope ?? 'bot',
    };
    if (params.description) body.description = params.description.trim();
    if (params.skillMd) body.skill_md = params.skillMd;
    if (params.replayYaml) body.replay_yaml = params.replayYaml;
    if (params.deviceId) body.device_id = params.deviceId;

    const res = await this.api.request<TeachSession>({
      method: 'POST',
      path: `/api/v1/teach/sessions/${encodeURIComponent(params.sessionId)}/save`,
      body,
      idempotencyKey: generateIdempotencyKey('ext-teach-save'),
    });
    if (!res.ok) {
      throw new Error(res.message);
    }
    logExtrasEvent(
      {
        outcome: 'teach_draft_saved',
        accountId: params.accountId,
        botId: params.botId,
        action: 'saveTeachDraft',
      },
      this.logger,
    );
    return res.data;
  }

  async runSavedSkill(params: {
    botId: string;
    skillName: string;
    conversationId?: string;
    prompt?: string;
    accountId?: string;
  }): Promise<{ conversationId: string; messageId: string; runId: string }> {
    let conversationId = params.conversationId;
    if (!conversationId) {
      const convRes = await this.api.createConversation(params.botId, {
        title: `Run ${params.skillName}`,
      });
      if (!convRes.ok || !convRes.data.id) {
        throw new Error(convRes.ok ? 'Conversation ID missing.' : convRes.message);
      }
      conversationId = convRes.data.id;
    }
    const content = params.prompt?.trim()
      ? `Run skill "${params.skillName}": ${params.prompt.trim()}`
      : `Run skill "${params.skillName}"`;
    const msgRes = await this.api.sendMessage(
      conversationId,
      {
        blocks: [{ kind: 'text', text: content }],
        text: content,
        origin: 'extension',
      },
      generateIdempotencyKey('ext-skill-run'),
    );
    if (!msgRes.ok) {
      throw new Error(msgRes.message);
    }
    logExtrasEvent(
      {
        outcome: 'teach_skill_run',
        accountId: params.accountId,
        botId: params.botId,
        action: 'runSavedSkill',
      },
      this.logger,
    );
    return {
      conversationId,
      messageId: msgRes.data.messageId,
      runId: msgRes.data.runId,
    };
  }
}
