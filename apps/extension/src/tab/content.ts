import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from '../core/buildinfo.ts';
import {
  evaluateSiteBlocklist,
  sanitizeSourceUrl,
} from '../send/blocklist.ts';
import {
  type TabConsentClient,
} from './consent-store.ts';
import {
  ConsoleTabLogger,
  createTabLogEvent,
  type ExtTabLogger,
} from './logging.ts';

export const HUGO_TAB_BANNER_ID = 'hugo-ext-tab-control-banner';

export interface TabSnapshotNode {
  readonly ref: string;
  readonly role: string;
  readonly name: string;
  readonly value?: string;
  readonly sensitive?: boolean;
  readonly interactive?: boolean;
  readonly disabled?: boolean;
  readonly checked?: boolean;
  readonly selected?: boolean;
}

export interface TabAccessibilitySnapshot {
  readonly url: string;
  readonly title: string;
  readonly nodes: readonly TabSnapshotNode[];
  readonly compactTree: string;
  readonly tainted: true;
  readonly bannerVisible: boolean;
}

export type TabActionRequest =
  | { readonly kind: 'snapshot' }
  | { readonly kind: 'click'; readonly ref: string; readonly doubleClick?: boolean }
  | {
      readonly kind: 'type';
      readonly ref: string;
      readonly text: string;
      readonly clearFirst?: boolean;
      readonly submit?: boolean;
      readonly secret?: boolean;
    }
  | { readonly kind: 'select'; readonly ref: string; readonly values: readonly string[] }
  | { readonly kind: 'press'; readonly key: string; readonly ref?: string }
  | { readonly kind: 'extract'; readonly ref?: string; readonly mode?: 'text' | 'table' }
  | {
      readonly kind: 'wait';
      readonly ref?: string;
      readonly selector?: string;
      readonly text?: string;
      readonly timeoutMs?: number;
    }
  | { readonly kind: 'navigate'; readonly url: string }
  | { readonly kind: 'download'; readonly ref: string };

export type TabActionResult =
  | {
      readonly ok: true;
      readonly kind: 'snapshot';
      readonly snapshot: TabAccessibilitySnapshot;
    }
  | {
      readonly ok: true;
      readonly kind: 'click' | 'type' | 'select' | 'press' | 'wait';
      readonly ref?: string;
      readonly bannerVisible: boolean;
      readonly tainted: true;
    }
  | {
      readonly ok: true;
      readonly kind: 'navigate';
      readonly url: string;
      readonly title: string;
      readonly bannerVisible: boolean;
      readonly tainted: true;
    }
  | {
      readonly ok: true;
      readonly kind: 'extract';
      readonly text: string;
      readonly tainted: true;
      readonly bannerVisible: boolean;
    }
  | {
      readonly ok: true;
      readonly kind: 'download';
      readonly filename: string;
      readonly href?: string;
      readonly bannerVisible: boolean;
      readonly tainted: true;
    }
  | {
      readonly ok: false;
      readonly errorCode:
        | 'consent_required'
        | 'blocked_site'
        | 'unknown_element_ref'
        | 'timeout'
        | 'invalid_input';
      readonly message: string;
    };

const SENSITIVE_AUTOCOMPLETE = new Set([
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

const SENSITIVE_KEYWORD_RE =
  /\b(?:password|passwd|passphrase|passcode|pwd|otp|totp|mfa|2fa|pin|token|secret|apikey|api key|private key|access key|client secret|signing key|credential|credentials|credit card|card number|cc number|cvv|cvc|cvn|csc|security code|ssn|social security|tax id|routing number|account number|bank account|iban|swift|one time code|verification code|auth code)\b/i;

function normalizeMatchText(raw: string): string {
  return raw
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[_\-./]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

function clampText(raw: string, maxLen = 160): string {
  const cleaned = raw.replace(/\s+/g, ' ').trim();
  return cleaned.length <= maxLen ? cleaned : cleaned.slice(0, maxLen);
}

function getElementLabel(el: Element, doc: Document): string {
  const ariaLabelledBy = (el.getAttribute('aria-labelledby') ?? '').trim();
  if (ariaLabelledBy) {
    const parts: string[] = [];
    for (const id of ariaLabelledBy.split(/\s+/)) {
      const refEl = doc.getElementById(id);
      if (refEl) {
        const text = clampText(refEl.textContent ?? '');
        if (text) parts.push(text);
      }
    }
    if (parts.length > 0) return parts.join(' ');
  }

  const ariaLabel = clampText(el.getAttribute('aria-label') ?? '');
  if (ariaLabel) return ariaLabel;

  const htmlEl = el as HTMLInputElement;
  if ('labels' in htmlEl && htmlEl.labels && htmlEl.labels.length > 0) {
    const parts: string[] = [];
    for (let i = 0; i < htmlEl.labels.length; i += 1) {
      const text = clampText(htmlEl.labels[i]?.textContent ?? '');
      if (text) parts.push(text);
    }
    if (parts.length > 0) return parts.join(' ');
  }

  if (el.id) {
    const forLabel = doc.querySelector(`label[for="${el.id.replace(/"/g, '\\"')}"]`);
    if (forLabel) {
      const text = clampText(forLabel.textContent ?? '');
      if (text) return text;
    }
  }

  const wrappingLabel = el.closest('label');
  if (wrappingLabel) {
    const clone = wrappingLabel.cloneNode(true) as Element;
    clone.querySelectorAll('input,textarea,select').forEach((n) => n.remove());
    const text = clampText(clone.textContent ?? '');
    if (text) return text;
  }

  return '';
}

/**
 * Mirrors internal/browser/snapshot/sensitive.go and internal/teach/recorder/recorder.js:
 * detects password, OTP, payment, SSN, and credential fields so their values are
 * ALWAYS masked to "" in accessibility snapshots and extractions.
 */
export function isSensitiveElement(el: Element, doc: Document): boolean {
  const tag = el.tagName.toUpperCase();
  const attrType = (el.getAttribute('type') ?? '').toLowerCase().trim();
  const propType =
    tag === 'INPUT' ? ((el as HTMLInputElement).type ?? '').toLowerCase().trim() : '';

  if (attrType === 'password' || propType === 'password') {
    return true;
  }

  if (
    el.getAttribute('data-sensitive') === 'true' ||
    el.closest('[data-sensitive="true"]') !== null
  ) {
    return true;
  }

  const isValueBearing =
    tag === 'INPUT' ||
    tag === 'TEXTAREA' ||
    tag === 'SELECT' ||
    (el as HTMLElement).isContentEditable === true ||
    ['textbox', 'searchbox', 'combobox', 'spinbutton'].includes(
      (el.getAttribute('role') ?? '').toLowerCase().trim(),
    );

  if (!isValueBearing) {
    return false;
  }

  const ac = (el.getAttribute('autocomplete') ?? '').toLowerCase().trim();
  if (ac) {
    for (const token of ac.split(/\s+/)) {
      if (SENSITIVE_AUTOCOMPLETE.has(token)) {
        return true;
      }
    }
  }

  const haystack = normalizeMatchText(
    [
      el.getAttribute('name') ?? '',
      el.id ?? '',
      ac,
      el.getAttribute('placeholder') ?? '',
      el.getAttribute('aria-label') ?? '',
      el.getAttribute('data-testid') ?? '',
      getElementLabel(el, doc),
    ].join(' '),
  );

  return haystack !== '' && SENSITIVE_KEYWORD_RE.test(haystack);
}

function getElementRole(el: Element): string {
  const explicit = (el.getAttribute('role') ?? '').trim().split(/\s+/)[0];
  if (explicit) {
    return explicit.toLowerCase();
  }
  const tag = el.tagName.toLowerCase();
  switch (tag) {
    case 'a':
      return el.hasAttribute('href') ? 'link' : '';
    case 'button':
    case 'summary':
      return 'button';
    case 'textarea':
      return 'textbox';
    case 'select':
      return (el as HTMLSelectElement).multiple ? 'listbox' : 'combobox';
    case 'input': {
      const t = (el.getAttribute('type') ?? 'text').toLowerCase();
      switch (t) {
        case 'hidden':
          return '';
        case 'button':
        case 'submit':
        case 'reset':
          return 'button';
        case 'checkbox':
          return 'checkbox';
        case 'radio':
          return 'radio';
        case 'search':
          return 'searchbox';
        case 'number':
          return 'spinbutton';
        default:
          return 'textbox';
      }
    }
    case 'h1':
    case 'h2':
    case 'h3':
    case 'h4':
    case 'h5':
    case 'h6':
      return 'heading';
    case 'table':
      return 'table';
    case 'tr':
      return 'row';
    case 'td':
      return 'cell';
    case 'th':
      return 'columnheader';
    default:
      return '';
  }
}

function isInteractiveRole(role: string): boolean {
  return (
    role === 'button' ||
    role === 'link' ||
    role === 'textbox' ||
    role === 'searchbox' ||
    role === 'combobox' ||
    role === 'listbox' ||
    role === 'checkbox' ||
    role === 'radio' ||
    role === 'spinbutton'
  );
}

function isValueBearingControl(el: Element): boolean {
  const tag = el.tagName.toUpperCase();
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
    return true;
  }
  if ((el as HTMLElement).isContentEditable === true) {
    return true;
  }
  const role = (el.getAttribute('role') ?? '').toLowerCase().trim();
  return (
    role === 'textbox' ||
    role === 'searchbox' ||
    role === 'combobox' ||
    role === 'listbox' ||
    role === 'spinbutton'
  );
}

const REDACT_MARKER_ATTR = 'data-hugo-sensitive-redact-tmp';

function extractSafeText(root: Element, doc: Document, maxLen: number): string {
  if (isSensitiveElement(root, doc)) {
    return '';
  }
  const marked: Element[] = [];
  const all = Array.from(root.querySelectorAll('*'));
  for (const child of all) {
    if (
      child.id === HUGO_TAB_BANNER_ID ||
      isSensitiveElement(child, doc)
    ) {
      child.setAttribute(REDACT_MARKER_ATTR, '1');
      marked.push(child);
    }
  }
  try {
    const clone = root.cloneNode(true) as Element;
    clone.querySelector(`#${HUGO_TAB_BANNER_ID}`)?.remove();
    clone.querySelectorAll(`[${REDACT_MARKER_ATTR}="1"]`).forEach((node) => {
      node.remove();
    });
    clone.querySelectorAll('script,style,noscript').forEach((node) => {
      node.remove();
    });
    return clampText(clone.textContent ?? '', maxLen);
  } finally {
    for (const child of marked) {
      child.removeAttribute(REDACT_MARKER_ATTR);
    }
  }
}

function getAccessibleName(el: Element, doc: Document, sensitive = false): string {
  const label = getElementLabel(el, doc);
  if (label) return label;

  const tag = el.tagName.toUpperCase();
  if (tag === 'INPUT') {
    const input = el as HTMLInputElement;
    const t = (el.getAttribute('type') ?? input.type ?? 'text').toLowerCase();
    if (!sensitive && (t === 'button' || t === 'submit' || t === 'reset')) {
      return clampText(input.value ?? '');
    }
    const placeholder = clampText(el.getAttribute('placeholder') ?? '');
    if (placeholder) return placeholder;
    return '';
  }

  if (tag === 'TEXTAREA') {
    const placeholder = clampText(el.getAttribute('placeholder') ?? '');
    if (placeholder) return placeholder;
    return '';
  }

  if (sensitive || isValueBearingControl(el)) {
    const placeholder = clampText(el.getAttribute('placeholder') ?? '');
    if (placeholder) return placeholder;
    return '';
  }

  return extractSafeText(el, doc, 160);
}

function buildElementSignature(el: Element, role: string, name: string, index: number): string {
  const testId = el.getAttribute('data-testid') ?? '';
  const id = el.id ?? '';
  if (testId) return `${role}|testid:${testId}`;
  if (id) return `${role}|id:${id}`;
  return `${role}|name:${name}|idx:${index}`;
}

export function normalizeRef(ref: string): string {
  const trimmed = ref.trim();
  if (trimmed.startsWith('[') && trimmed.endsWith(']')) {
    return trimmed.slice(1, -1).trim();
  }
  return trimmed;
}

export function renderCompactSnapshotTree(
  url: string,
  title: string,
  nodes: readonly TabSnapshotNode[],
): string {
  const lines: string[] = [`Page: ${title} (${url})`];
  for (const node of nodes) {
    let line = `- [${node.ref}] ${node.role} ${JSON.stringify(node.name)}`;
    if (node.sensitive) {
      line += ' (sensitive, value masked)';
    } else if (node.value) {
      line += ` value=${JSON.stringify(node.value)}`;
    }
    lines.push(line);
  }
  return lines.join('\n');
}

/**
 * Mounts or updates the visible tab control banner at the top of the page so
 * the person always sees when a bot controls their tab and can revoke control
 * in one click.
 */
export function showControlBanner(
  doc: Document,
  params: {
    readonly botName: string;
    readonly origin: string;
    readonly onRevoke: () => void | Promise<void>;
  },
): HTMLElement {
  let banner = doc.getElementById(HUGO_TAB_BANNER_ID);
  if (!banner) {
    banner = doc.createElement('div');
    banner.id = HUGO_TAB_BANNER_ID;
    banner.setAttribute('data-testid', 'ext-tab-banner');
    banner.setAttribute('role', 'status');
    banner.setAttribute('aria-live', 'polite');
    banner.style.position = 'fixed';
    banner.style.top = '0';
    banner.style.left = '0';
    banner.style.right = '0';
    banner.style.zIndex = '2147483647';
    banner.style.display = 'flex';
    banner.style.alignItems = 'center';
    banner.style.justifyContent = 'space-between';
    banner.style.gap = '12px';
    banner.style.padding = '8px 14px';
    banner.style.backgroundColor = '#0f2942';
    banner.style.color = '#f8fafc';
    banner.style.borderBottom = '2px solid #00dfc4';
    banner.style.fontFamily = 'system-ui, sans-serif';
    banner.style.fontSize = '13px';
    doc.body?.prepend(banner);
  }

  banner.textContent = '';
  const textSpan = doc.createElement('span');
  textSpan.setAttribute('data-testid', 'ext-tab-banner-label');
  textSpan.textContent = `HuGo (${params.botName}) is controlling this tab (${params.origin}) — Active control`;

  const revokeBtn = doc.createElement('button');
  revokeBtn.type = 'button';
  revokeBtn.setAttribute('data-testid', 'ext-tab-banner-revoke');
  revokeBtn.textContent = 'Stop & revoke';
  revokeBtn.style.padding = '4px 10px';
  revokeBtn.style.borderRadius = '6px';
  revokeBtn.style.border = '1px solid #f87171';
  revokeBtn.style.backgroundColor = '#3a191c';
  revokeBtn.style.color = '#f87171';
  revokeBtn.style.cursor = 'pointer';
  revokeBtn.addEventListener('click', () => {
    void params.onRevoke();
  });

  banner.append(textSpan, revokeBtn);
  return banner;
}

export function hideControlBanner(doc: Document): void {
  const banner = doc.getElementById(HUGO_TAB_BANNER_ID);
  if (banner) {
    banner.remove();
  }
}

export function isControlBannerVisible(doc: Document): boolean {
  return doc.getElementById(HUGO_TAB_BANNER_ID) !== null;
}

export interface TabContentControllerOptions {
  readonly doc: Document;
  readonly tabId: number;
  readonly botId: string;
  readonly botName?: string;
  readonly sessionId: string;
  readonly runId?: string;
  readonly consent: TabConsentClient;
  readonly getUrl?: () => string;
  readonly onNavigate?: (nextUrl: string) => void;
  readonly extraBlockedDomains?: readonly string[];
  readonly logger?: ExtTabLogger;
  readonly buildInfo?: ExtensionBuildInfo;
}

function tryOriginOf(rawUrl: string): string | undefined {
  try {
    const parsed = new URL(rawUrl.trim());
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      return parsed.origin;
    }
    return undefined;
  } catch {
    return undefined;
  }
}

function isGrantExpired(expiresAt: string | undefined, nowMs: number): boolean {
  if (!expiresAt) return false;
  const parsed = Date.parse(expiresAt);
  return Number.isFinite(parsed) && parsed <= nowMs;
}

/**
 * In-page content controller for "Work in my tab" (`EXT-TAB`).
 * Enforces non-overridable blocklist + per-site/per-session consent BEFORE
 * reading or mutating any DOM node, maintains stable `[eN]` refs across
 * snapshots, masks sensitive input values, marks all reads `tainted: true`,
 * and keeps the visible control banner mounted throughout active control.
 */
export class TabContentController {
  private readonly doc: Document;
  private readonly tabId: number;
  private readonly botId: string;
  private readonly botName: string;
  private readonly sessionId: string;
  private readonly runId: string;
  private readonly consent: TabConsentClient;
  private readonly getUrl: () => string;
  private readonly onNavigate?: (nextUrl: string) => void;
  private readonly extraBlockedDomains: readonly string[];
  private readonly logger: ExtTabLogger;
  private readonly buildInfo: ExtensionBuildInfo;

  private readonly sigToRef = new Map<string, string>();
  private readonly refToElement = new Map<string, Element>();
  private nextRefSeq = 1;
  private unsubscribeConsent?: () => void;

  constructor(options: TabContentControllerOptions) {
    this.doc = options.doc;
    this.tabId = options.tabId;
    this.botId = options.botId;
    this.botName = (options.botName ?? '').trim() || options.botId;
    this.sessionId = options.sessionId;
    this.runId = options.runId ?? '';
    this.consent = options.consent;
    this.getUrl =
      options.getUrl ??
      (() => this.doc.location?.href ?? 'about:blank');
    this.onNavigate = options.onNavigate;
    this.extraBlockedDomains = options.extraBlockedDomains ?? [];
    this.logger = options.logger ?? new ConsoleTabLogger();
    this.buildInfo = options.buildInfo ?? EXTENSION_BUILD_INFO;

    this.unsubscribeConsent = this.consent.subscribe((grants) => {
      const currentOrigin = tryOriginOf(this.getUrl());
      const nowMs = Date.now();
      const stillActive =
        Boolean(currentOrigin) &&
        grants.some(
          (g) =>
            g.active &&
            !g.revokedAt &&
            !isGrantExpired(g.expiresAt, nowMs) &&
            g.origin === currentOrigin &&
            g.tabId === this.tabId &&
            g.botId === this.botId &&
            g.sessionId === this.sessionId,
        );
      if (!stillActive) {
        hideControlBanner(this.doc);
        this.logger.emit(
          createTabLogEvent(
            {
              action: 'banner_cleared',
              outcome: 'banner_cleared',
              bot_id: this.botId,
              run_id: this.runId,
            },
            this.buildInfo,
          ),
        );
      }
    });
  }

  dispose(): void {
    this.unsubscribeConsent?.();
    this.unsubscribeConsent = undefined;
    hideControlBanner(this.doc);
  }

  private async verifyConsentedAndShowBanner(targetUrl?: string): Promise<
    | { readonly ok: true; readonly origin: string; readonly url: string }
    | { readonly ok: false; readonly errorCode: 'consent_required' | 'blocked_site'; readonly message: string }
  > {
    const url = targetUrl ?? this.getUrl();
    const check = await this.consent.checkConsent({
      url,
      tabId: this.tabId,
      botId: this.botId,
      sessionId: this.sessionId,
      runId: this.runId,
      extraBlockedDomains: this.extraBlockedDomains,
    });
    if (!check.allowed) {
      hideControlBanner(this.doc);
      return {
        ok: false,
        errorCode: check.code,
        message: check.reason,
      };
    }

    showControlBanner(this.doc, {
      botName: check.grant.botName || this.botName,
      origin: check.grant.origin,
      onRevoke: async () => {
        await this.consent.revokeTab(this.tabId);
        hideControlBanner(this.doc);
      },
    });
    this.logger.emit(
      createTabLogEvent(
        {
          action: 'banner_shown',
          outcome: 'banner_shown',
          account_id: check.grant.accountId,
          bot_id: this.botId,
          run_id: this.runId,
        },
        this.buildInfo,
      ),
    );
    return {
      ok: true,
      origin: check.grant.origin,
      url: sanitizeSourceUrl(url),
    };
  }

  private captureSnapshotInternal(sanitizedUrl: string): TabAccessibilitySnapshot {
    this.refToElement.clear();
    const nodes: TabSnapshotNode[] = [];
    const selector =
      'h1,h2,h3,h4,h5,h6,a[href],button,input,textarea,select,table,tr,[role]';
    const elements = Array.from(this.doc.querySelectorAll(selector));

    let seenIndex = 0;
    for (const el of elements) {
      if (el.id === HUGO_TAB_BANNER_ID || el.closest(`#${HUGO_TAB_BANNER_ID}`)) {
        continue;
      }
      const role = getElementRole(el);
      if (!role) continue;

      const sensitive = isSensitiveElement(el, this.doc);
      const name = getAccessibleName(el, this.doc, sensitive);
      if (!name && !isInteractiveRole(role)) {
        continue;
      }

      const sig = buildElementSignature(el, role, name, seenIndex);
      seenIndex += 1;
      let ref = this.sigToRef.get(sig);
      if (!ref) {
        ref = `e${this.nextRefSeq}`;
        this.nextRefSeq += 1;
        this.sigToRef.set(sig, ref);
      }
      this.refToElement.set(ref, el);

      let value = '';
      if (!sensitive) {
        const tag = el.tagName.toUpperCase();
        if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
          value = clampText((el as HTMLInputElement).value ?? '', 512);
        }
      }

      const disabled =
        el.hasAttribute('disabled') ||
        el.getAttribute('aria-disabled') === 'true';

      nodes.push({
        ref,
        role,
        name,
        ...(sensitive ? { value: '', sensitive: true } : value ? { value } : {}),
        ...(isInteractiveRole(role) ? { interactive: true } : {}),
        ...(disabled ? { disabled: true } : {}),
      });
    }

    const title = (this.doc.title ?? '').trim() || sanitizedUrl;
    const compactTree = renderCompactSnapshotTree(sanitizedUrl, title, nodes);
    return {
      url: sanitizedUrl,
      title,
      nodes,
      compactTree,
      tainted: true,
      bannerVisible: isControlBannerVisible(this.doc),
    };
  }

  private resolveRef(rawRef: string): Element | undefined {
    const key = normalizeRef(rawRef);
    return this.refToElement.get(key);
  }

  async execute(action: TabActionRequest): Promise<TabActionResult> {
    if (action.kind === 'navigate') {
      const currentUrl = (this.getUrl() ?? '').trim();
      if (currentUrl && currentUrl.toLowerCase() !== 'about:blank') {
        const currentBlock = evaluateSiteBlocklist(
          currentUrl,
          this.extraBlockedDomains,
        );
        if (currentBlock.blocked) {
          hideControlBanner(this.doc);
          return {
            ok: false,
            errorCode: 'blocked_site',
            message:
              currentBlock.reason ??
              'Blocked by non-overridable site policy: current tab cannot be controlled.',
          };
        }
        const currentConsent = await this.consent.checkConsent({
          url: currentUrl,
          tabId: this.tabId,
          botId: this.botId,
          sessionId: this.sessionId,
          runId: this.runId,
          extraBlockedDomains: this.extraBlockedDomains,
        });
        if (!currentConsent.allowed) {
          hideControlBanner(this.doc);
          return {
            ok: false,
            errorCode: currentConsent.code,
            message: currentConsent.reason,
          };
        }
      }

      const targetBlock = evaluateSiteBlocklist(
        action.url,
        this.extraBlockedDomains,
      );
      if (targetBlock.blocked) {
        return {
          ok: false,
          errorCode: 'blocked_site',
          message:
            targetBlock.reason ??
            'Blocked by non-overridable site policy: navigation refused.',
        };
      }
      const gate = await this.verifyConsentedAndShowBanner(action.url);
      if (!gate.ok) {
        return gate;
      }
      if (this.onNavigate) {
        this.onNavigate(action.url);
      }
      this.sigToRef.clear();
      this.refToElement.clear();
      this.nextRefSeq = 1;
      const sanitizedTarget = sanitizeSourceUrl(action.url);
      const postOrigin = tryOriginOf(this.getUrl());
      const title =
        postOrigin && postOrigin === targetBlock.origin
          ? (this.doc.title ?? '').trim() || sanitizedTarget
          : sanitizedTarget;
      return {
        ok: true,
        kind: 'navigate',
        url: sanitizedTarget,
        title,
        bannerVisible: isControlBannerVisible(this.doc),
        tainted: true,
      };
    }

    const gate = await this.verifyConsentedAndShowBanner();
    if (!gate.ok) {
      return gate;
    }

    switch (action.kind) {
      case 'snapshot': {
        const snapshot = this.captureSnapshotInternal(gate.url);
        return { ok: true, kind: 'snapshot', snapshot };
      }
      case 'click': {
        const el = this.resolveRef(action.ref);
        if (!el) {
          return {
            ok: false,
            errorCode: 'unknown_element_ref',
            message: `Unknown element ref ${action.ref}; capture a fresh snapshot.`,
          };
        }
        (el as HTMLElement).focus?.();
        (el as HTMLElement).click?.();
        if (action.doubleClick) {
          el.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }));
        }
        return {
          ok: true,
          kind: 'click',
          ref: normalizeRef(action.ref),
          bannerVisible: isControlBannerVisible(this.doc),
          tainted: true,
        };
      }
      case 'type': {
        const el = this.resolveRef(action.ref);
        if (!el) {
          return {
            ok: false,
            errorCode: 'unknown_element_ref',
            message: `Unknown element ref ${action.ref}; capture a fresh snapshot.`,
          };
        }
        const input = el as HTMLInputElement | HTMLTextAreaElement;
        input.focus?.();
        const nextVal = action.clearFirst ? action.text : `${input.value ?? ''}${action.text}`;
        input.value = nextVal;
        input.dispatchEvent(new Event('input', { bubbles: true }));
        input.dispatchEvent(new Event('change', { bubbles: true }));
        if (action.submit) {
          input.dispatchEvent(
            new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }),
          );
          input.form?.requestSubmit?.();
        }
        return {
          ok: true,
          kind: 'type',
          ref: normalizeRef(action.ref),
          bannerVisible: isControlBannerVisible(this.doc),
          tainted: true,
        };
      }
      case 'select': {
        const el = this.resolveRef(action.ref);
        if (!el || el.tagName.toUpperCase() !== 'SELECT') {
          return {
            ok: false,
            errorCode: 'unknown_element_ref',
            message: `Select element ref ${action.ref} not found.`,
          };
        }
        const selectEl = el as HTMLSelectElement;
        const wanted = new Set(action.values);
        for (const opt of Array.from(selectEl.options)) {
          opt.selected = wanted.has(opt.value) || wanted.has(opt.text);
        }
        selectEl.dispatchEvent(new Event('change', { bubbles: true }));
        return {
          ok: true,
          kind: 'select',
          ref: normalizeRef(action.ref),
          bannerVisible: isControlBannerVisible(this.doc),
          tainted: true,
        };
      }
      case 'press': {
        const target = action.ref
          ? this.resolveRef(action.ref)
          : (this.doc.activeElement ?? this.doc.body);
        if (!target) {
          return {
            ok: false,
            errorCode: 'unknown_element_ref',
            message: `Target ref ${action.ref ?? ''} not found.`,
          };
        }
        target.dispatchEvent(
          new KeyboardEvent('keydown', { key: action.key, bubbles: true }),
        );
        target.dispatchEvent(
          new KeyboardEvent('keyup', { key: action.key, bubbles: true }),
        );
        return {
          ok: true,
          kind: 'press',
          ...(action.ref ? { ref: normalizeRef(action.ref) } : {}),
          bannerVisible: isControlBannerVisible(this.doc),
          tainted: true,
        };
      }
      case 'extract': {
        const root = action.ref ? this.resolveRef(action.ref) : this.doc.body;
        if (!root) {
          return {
            ok: false,
            errorCode: 'unknown_element_ref',
            message: `Extract ref ${action.ref ?? ''} not found.`,
          };
        }
        const text = extractSafeText(root, this.doc, 16000);
        return {
          ok: true,
          kind: 'extract',
          text,
          tainted: true,
          bannerVisible: isControlBannerVisible(this.doc),
        };
      }
      case 'wait': {
        const matchesNow = (): boolean => {
          if (action.ref && this.resolveRef(action.ref)) return true;
          if (action.selector && this.doc.querySelector(action.selector)) return true;
          if (
            action.text &&
            (this.doc.body?.textContent ?? '').includes(action.text)
          ) {
            return true;
          }
          return !action.ref && !action.selector && !action.text;
        };
        if (matchesNow()) {
          return {
            ok: true,
            kind: 'wait',
            ...(action.ref ? { ref: normalizeRef(action.ref) } : {}),
            bannerVisible: isControlBannerVisible(this.doc),
            tainted: true,
          };
        }
        const deadline = Date.now() + Math.min(action.timeoutMs ?? 500, 5000);
        while (Date.now() < deadline) {
          await new Promise((resolve) => setTimeout(resolve, 20));
          if (matchesNow()) {
            return {
              ok: true,
              kind: 'wait',
              ...(action.ref ? { ref: normalizeRef(action.ref) } : {}),
              bannerVisible: isControlBannerVisible(this.doc),
              tainted: true,
            };
          }
        }
        return {
          ok: false,
          errorCode: 'timeout',
          message: 'Timed out waiting for requested page condition.',
        };
      }
      case 'download': {
        const el = this.resolveRef(action.ref);
        if (!el) {
          return {
            ok: false,
            errorCode: 'unknown_element_ref',
            message: `Download ref ${action.ref} not found.`,
          };
        }
        (el as HTMLElement).click?.();
        const filename =
          el.getAttribute('download') ||
          el.getAttribute('data-download-filename') ||
          'export.csv';
        const href = el.getAttribute('href') ?? undefined;
        return {
          ok: true,
          kind: 'download',
          filename,
          ...(href ? { href } : {}),
          bannerVisible: isControlBannerVisible(this.doc),
          tainted: true,
        };
      }
      default: {
        const exhaustive: never = action;
        return {
          ok: false,
          errorCode: 'invalid_input',
          message: `Unsupported tab action: ${String(exhaustive)}`,
        };
      }
    }
  }
}
