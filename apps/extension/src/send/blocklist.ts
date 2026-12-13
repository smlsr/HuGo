export type SiteBlockCategory =
  | 'restricted_scheme'
  | 'banking'
  | 'password_managers'
  | 'health_portals'
  | 'cloud_metadata'
  | 'custom_blocklist'
  | 'invalid_url';

export interface SiteBlockDecision {
  readonly blocked: boolean;
  readonly category?: SiteBlockCategory;
  readonly pattern?: string;
  readonly reason?: string;
  readonly origin?: string;
  readonly host?: string;
}

/**
 * Canonical non-overridable restricted URI schemes mirrored from
 * internal/browser/sitepolicy/defaults.yaml (BRW-SITEPOLICY, D-047).
 */
export const BLOCKED_SCHEMES: readonly string[] = [
  'chrome:',
  'chrome-extension:',
  'chrome-untrusted:',
  'devtools:',
  'edge:',
  'about:',
  'file:',
  'javascript:',
  'data:',
  'blob:',
  'filesystem:',
  'ftp:',
  'view-source:',
] as const;

interface BuiltinBlockCategory {
  readonly name: Exclude<SiteBlockCategory, 'restricted_scheme' | 'custom_blocklist' | 'invalid_url'>;
  readonly label: string;
  readonly patterns: readonly string[];
}

/**
 * Canonical non-overridable sensitive-site blocklist mirrored from
 * internal/browser/sitepolicy/defaults.yaml. Bots and user allowlists can
 * never override entries in this list.
 */
export const BUILTIN_BLOCK_CATEGORIES: readonly BuiltinBlockCategory[] = [
  {
    name: 'banking',
    label: 'banking and financial portal',
    patterns: [
      'chase.com',
      'jpmorgan.com',
      'bankofamerica.com',
      'wellsfargo.com',
      'citibank.com',
      'citi.com',
      'capitalone.com',
      'usbank.com',
      'pnc.com',
      'truist.com',
      'tdbank.com',
      'hsbc.com',
      'barclays.com',
      'barclays.co.uk',
      'lloydsbank.com',
      'natwest.com',
      'rbs.co.uk',
      'santander.com',
      'bnpparibas.com',
      'ing.com',
      'ubs.com',
      'rbcroyalbank.com',
      'scotiabank.com',
      'bmo.com',
      'cibc.com',
      'schwab.com',
      'fidelity.com',
      'vanguard.com',
      'etrade.com',
      'morganstanley.com',
      'goldmansachs.com',
      'americanexpress.com',
      'discover.com',
      'ally.com',
      'paypal.com',
      'venmo.com',
      'coinbase.com',
      'kraken.com',
      'binance.com',
      'robinhood.com',
      '*.bank',
      'bank.*',
      '*.bank.*',
      '*.banking',
      'banking.*',
      '*.banking.*',
      'onlinebanking.*',
      '*.onlinebanking.*',
    ],
  },
  {
    name: 'password_managers',
    label: 'password manager or credential vault',
    patterns: [
      '1password.com',
      '1password.eu',
      '1password.ca',
      'bitwarden.com',
      'bitwarden.eu',
      'lastpass.com',
      'dashlane.com',
      'keepersecurity.com',
      'keepersecurity.eu',
      'nordpass.com',
      'pass.proton.me',
      'roboform.com',
      'enpass.io',
      'passwords.google.com',
    ],
  },
  {
    name: 'health_portals',
    label: 'patient health portal',
    patterns: [
      'mychart.com',
      'mychart.org',
      'mychart.*',
      '*.mychart.*',
      'patientportal.*',
      '*.patientportal.*',
      'healthportal.*',
      '*.healthportal.*',
      'followmyhealth.com',
      'myhealthone.com',
      'healow.com',
      'athenahealth.com',
      'kp.org',
      'myuhc.com',
      'anthem.com',
      'cigna.com',
      'aetna.com',
      'humana.com',
      'questdiagnostics.com',
      'labcorp.com',
      'healthcare.gov',
      'myhealth.va.gov',
    ],
  },
  {
    name: 'cloud_metadata',
    label: 'cloud instance metadata endpoint',
    patterns: [
      'metadata',
      'metadata.google.internal',
      'metadata.goog',
      'metadata.azure.internal',
      'metadata.packet.net',
      'metadata.tencentyun.com',
      'metadata.platformequinix.com',
      'instance-data',
      'instance-data.ec2.internal',
      '169.254.169.254',
      '169.254.170.2',
      '100.100.100.200',
      '192.0.0.192',
      'fd00:ec2::254',
    ],
  },
] as const;

const SENSITIVE_QUERY_PARAM_RE =
  /(?:token|secret|key|sig|signature|credential|password|passwd|pwd|auth|code|session|jwt|bearer|x-amz-|x-goog-)/i;

function normalizeHost(rawHost: string): string {
  return rawHost.trim().toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '');
}

/**
 * Normalizes a custom blocklist entry that may include a scheme, port, or path
 * (for example `https://example.com:8443/path`) into a bare lowercase host pattern.
 */
function normalizeBlockPattern(rawPattern: string): string {
  let trimmed = rawPattern.trim().toLowerCase();
  if (!trimmed) {
    return '';
  }
  const schemeIdx = trimmed.indexOf('://');
  if (schemeIdx !== -1) {
    trimmed = trimmed.slice(schemeIdx + 3);
  }
  const slashIdx = trimmed.search(/[/?#]/);
  if (slashIdx !== -1) {
    trimmed = trimmed.slice(0, slashIdx);
  }
  const atIdx = trimmed.lastIndexOf('@');
  if (atIdx !== -1) {
    trimmed = trimmed.slice(atIdx + 1);
  }
  if (trimmed.startsWith('[')) {
    const closeIdx = trimmed.indexOf(']');
    if (closeIdx !== -1) {
      trimmed = trimmed.slice(1, closeIdx);
    }
  } else {
    const colonIdx = trimmed.indexOf(':');
    if (colonIdx !== -1 && trimmed.indexOf(':', colonIdx + 1) === -1) {
      trimmed = trimmed.slice(0, colonIdx);
    }
  }
  return normalizeHost(trimmed);
}

function parseIpv4Octets(host: string): readonly [number, number, number, number] | null {
  const parts = host.split('.');
  if (parts.length !== 4) return null;
  const nums: number[] = [];
  for (const part of parts) {
    if (!/^\d{1,3}$/.test(part)) return null;
    const n = Number(part);
    if (!Number.isInteger(n) || n < 0 || n > 255) return null;
    nums.push(n);
  }
  return [nums[0]!, nums[1]!, nums[2]!, nums[3]!];
}

function isBlockedIpv4(octets: readonly [number, number, number, number]): {
  readonly blocked: boolean;
  readonly pattern?: string;
} {
  const [a, b, c, d] = octets;
  // Unspecified 0.0.0.0
  if (a === 0 && b === 0 && c === 0 && d === 0) {
    return { blocked: true, pattern: '0.0.0.0' };
  }
  // Full IPv4 link-local / cloud metadata range 169.254.0.0/16
  if (a === 169 && b === 254) {
    return { blocked: true, pattern: '169.254.0.0/16' };
  }
  // Oracle Cloud IMDS 192.0.0.192
  if (a === 192 && b === 0 && c === 0 && d === 192) {
    return { blocked: true, pattern: '192.0.0.192' };
  }
  // Alibaba Cloud IMDS 100.100.100.200
  if (a === 100 && b === 100 && c === 100 && d === 200) {
    return { blocked: true, pattern: '100.100.100.200' };
  }
  return { blocked: false };
}

function expandIpv6Groups(raw: string): number[] | null {
  const zoneIdx = raw.indexOf('%');
  const clean = (zoneIdx === -1 ? raw : raw.slice(0, zoneIdx)).toLowerCase();
  if (!clean.includes(':')) return null;

  // Handle embedded dotted IPv4 tail (e.g. ::ffff:169.254.169.254).
  let addr = clean;
  const lastColon = addr.lastIndexOf(':');
  const tail = addr.slice(lastColon + 1);
  if (tail.includes('.')) {
    const octets = parseIpv4Octets(tail);
    if (!octets) return null;
    const hi = ((octets[0] << 8) | octets[1]).toString(16);
    const lo = ((octets[2] << 8) | octets[3]).toString(16);
    addr = `${addr.slice(0, lastColon + 1)}${hi}:${lo}`;
  }

  const halves = addr.split('::');
  if (halves.length > 2) return null;

  const parsePart = (part: string): number[] | null => {
    if (!part) return [];
    const segs = part.split(':');
    const out: number[] = [];
    for (const seg of segs) {
      if (!/^[0-9a-f]{1,4}$/.test(seg)) return null;
      out.push(Number.parseInt(seg, 16));
    }
    return out;
  };

  const left = parsePart(halves[0] ?? '');
  if (!left) return null;
  if (halves.length === 1) {
    return left.length === 8 ? left : null;
  }
  const right = parsePart(halves[1] ?? '');
  if (!right) return null;
  const missing = 8 - (left.length + right.length);
  if (missing < 0) return null;
  return [...left, ...new Array<number>(missing).fill(0), ...right];
}

function checkBlockedIpHost(host: string): {
  readonly blocked: boolean;
  readonly pattern?: string;
} {
  const v4 = parseIpv4Octets(host);
  if (v4) {
    return isBlockedIpv4(v4);
  }
  const v6 = expandIpv6Groups(host);
  if (!v6) {
    return { blocked: false };
  }
  // Unspecified ::
  if (v6.every((g) => g === 0)) {
    return { blocked: true, pattern: '::' };
  }
  // IPv6 link-local fe80::/10 (top 10 bits == 1111111010 => 0xfe80..0xfebf)
  if ((v6[0]! & 0xffc0) === 0xfe80) {
    return { blocked: true, pattern: 'fe80::/10' };
  }
  // AWS IPv6 IMDS fd00:ec2::254
  if (
    v6[0] === 0xfd00 &&
    v6[1] === 0x0ec2 &&
    v6[2] === 0 &&
    v6[3] === 0 &&
    v6[4] === 0 &&
    v6[5] === 0 &&
    v6[6] === 0 &&
    v6[7] === 0x0254
  ) {
    return { blocked: true, pattern: 'fd00:ec2::254' };
  }
  // IPv4-mapped IPv6 ::ffff:0:0/96 (both dotted and hex normalized by URL parser)
  if (
    v6[0] === 0 &&
    v6[1] === 0 &&
    v6[2] === 0 &&
    v6[3] === 0 &&
    v6[4] === 0 &&
    v6[5] === 0xffff
  ) {
    const mapped: [number, number, number, number] = [
      (v6[6]! >> 8) & 0xff,
      v6[6]! & 0xff,
      (v6[7]! >> 8) & 0xff,
      v6[7]! & 0xff,
    ];
    const check = isBlockedIpv4(mapped);
    if (check.blocked) {
      return { blocked: true, pattern: `::ffff:${check.pattern}` };
    }
  }
  return { blocked: false };
}

/**
 * Wraps untrusted web page text inside escaped `<untrusted_content>` delimiters
 * so the model and policy layer strictly distinguish browser DOM content from
 * user or system instructions. Any literal delimiter tags inside content are
 * escaped so untrusted page text can never break out of the boundary.
 */
export function wrapUntrustedContent(source: string, content: string): string {
  const safeSource = source.replace(/["<>]/g, '').trim() || 'browser';
  const escaped = content.replace(
    /<\s*(\/?)\s*untrusted_content/gi,
    (_m, slash: string) => `&lt;${slash}untrusted_content`,
  );
  return `<untrusted_content source="${safeSource}">\n${escaped}\n</untrusted_content>`;
}

/**
 * Matches a normalized hostname against a domain or wildcard label pattern.
 * - Exact domain patterns (e.g. `chase.com`) match `chase.com` and any
 *   subdomain (`secure.chase.com`), but never `not-chase.com`.
 * - Wildcard patterns (e.g. `*.bank`, `bank.*`, `*.mychart.*`) match dot-separated labels.
 */
export function matchHostPattern(host: string, rawPattern: string): boolean {
  const normalizedHost = normalizeHost(host);
  const pattern = normalizeHost(rawPattern);
  if (!normalizedHost || !pattern) {
    return false;
  }

  if (!pattern.includes('*')) {
    return (
      normalizedHost === pattern || normalizedHost.endsWith(`.${pattern}`)
    );
  }

  const hostLabels = normalizedHost.split('.');
  const patternLabels = pattern.split('.');

  const matchLabels = (hi: number, pi: number): boolean => {
    if (pi === patternLabels.length) {
      return hi === hostLabels.length;
    }
    const pLabel = patternLabels[pi] ?? '';
    if (pLabel === '*') {
      // '*' matches one or more hostname labels (matching sitepolicy semantics).
      for (let nextH = hi + 1; nextH <= hostLabels.length; nextH += 1) {
        if (matchLabels(nextH, pi + 1)) {
          return true;
        }
      }
      return false;
    }
    if (hi >= hostLabels.length) {
      return false;
    }
    const escaped = pLabel.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*');
    const re = new RegExp(`^${escaped}$`);
    if (!re.test(hostLabels[hi] ?? '')) {
      return false;
    }
    return matchLabels(hi + 1, pi + 1);
  };

  return matchLabels(0, 0);
}

/**
 * Evaluates rawUrl against the non-overridable HUGO sensitive-site blocklist
 * plus any optional additive org/user blocklist patterns. Fails closed on
 * empty, malformed, or non-http(s) URLs.
 */
export function evaluateSiteBlocklist(
  rawUrl: string,
  extraBlockedDomains: readonly string[] = [],
): SiteBlockDecision {
  const trimmed = rawUrl.trim();
  if (!trimmed) {
    return {
      blocked: true,
      category: 'invalid_url',
      reason: 'Page URL is empty and cannot be accessed.',
    };
  }

  const lower = trimmed.toLowerCase();
  for (const scheme of BLOCKED_SCHEMES) {
    if (lower.startsWith(scheme)) {
      return {
        blocked: true,
        category: 'restricted_scheme',
        pattern: scheme,
        reason: `Blocked by site policy: restricted scheme (${scheme}) cannot be sent or controlled.`,
      };
    }
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return {
      blocked: true,
      category: 'invalid_url',
      reason: 'Blocked by site policy: page URL is invalid.',
    };
  }

  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
    return {
      blocked: true,
      category: 'restricted_scheme',
      pattern: parsed.protocol,
      reason: `Blocked by site policy: scheme ${parsed.protocol} is not allowed.`,
    };
  }

  if (parsed.username !== '' || parsed.password !== '') {
    return {
      blocked: true,
      category: 'invalid_url',
      reason: 'Blocked by site policy: URLs with embedded credentials are not allowed.',
    };
  }

  const host = normalizeHost(parsed.hostname);
  if (!host) {
    return {
      blocked: true,
      category: 'invalid_url',
      reason: 'Blocked by site policy: page URL has no hostname.',
    };
  }

  const ipBlock = checkBlockedIpHost(host);
  if (ipBlock.blocked) {
    return {
      blocked: true,
      category: 'cloud_metadata',
      pattern: ipBlock.pattern,
      host,
      origin: parsed.origin,
      reason: `Blocked by non-overridable site policy: link-local, unspecified, or metadata address (${ipBlock.pattern}) is restricted.`,
    };
  }

  for (const category of BUILTIN_BLOCK_CATEGORIES) {
    for (const pattern of category.patterns) {
      if (matchHostPattern(host, pattern)) {
        return {
          blocked: true,
          category: category.name,
          pattern,
          host,
          origin: parsed.origin,
          reason: `Blocked by non-overridable site policy: ${category.label} (${pattern}) is restricted.`,
        };
      }
    }
  }

  for (const pattern of extraBlockedDomains) {
    const normalizedPattern = normalizeBlockPattern(pattern);
    if (normalizedPattern && matchHostPattern(host, normalizedPattern)) {
      return {
        blocked: true,
        category: 'custom_blocklist',
        pattern: normalizedPattern,
        host,
        origin: parsed.origin,
        reason: `Blocked by site policy: ${normalizedPattern} is on the configured blocklist.`,
      };
    }
  }

  return {
    blocked: false,
    host,
    origin: parsed.origin,
  };
}

/**
 * Strips embedded credentials, URL fragments, and sensitive query parameters
 * from a URL before attaching it as source metadata or recording it in an event.
 */
export function sanitizeSourceUrl(rawUrl: string): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) {
    return '';
  }
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
      parsed.username = '';
      parsed.password = '';
      parsed.hash = '';
      for (const key of Array.from(parsed.searchParams.keys())) {
        if (SENSITIVE_QUERY_PARAM_RE.test(key)) {
          parsed.searchParams.set(key, '[REDACTED]');
        }
      }
      return parsed.toString();
    }
  } catch {
    // Fall through to fallback sanitizer below.
  }
  const withoutHash = trimmed.split('#')[0] ?? '';
  return withoutHash
    .replace(/([a-zA-Z][a-zA-Z0-9+.-]*:\/\/)([^/\s:@?#]+):([^/\s@?#]+)@/g, '$1[REDACTED]@')
    .replace(/(^|[\s/"'<>])([^/\s:@?#]+):([^/\s@?#]+)@/g, '$1[REDACTED]@');
}
