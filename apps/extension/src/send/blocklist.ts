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
      'fd00:ec2::254',
    ],
  },
] as const;

const SENSITIVE_QUERY_PARAM_RE =
  /^(?:token|access_token|refresh_token|id_token|code|secret|password|passwd|pwd|api_?key|auth|session|session_id|sig|signature|credential|jwt|bearer)$/i;

function normalizeHost(rawHost: string): string {
  return rawHost.trim().toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '');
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

  const host = normalizeHost(parsed.hostname);
  if (!host) {
    return {
      blocked: true,
      category: 'invalid_url',
      reason: 'Blocked by site policy: page URL has no hostname.',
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
    const trimmedPattern = pattern.trim();
    if (trimmedPattern && matchHostPattern(host, trimmedPattern)) {
      return {
        blocked: true,
        category: 'custom_blocklist',
        pattern: trimmedPattern,
        host,
        origin: parsed.origin,
        reason: `Blocked by site policy: ${trimmedPattern} is on the configured blocklist.`,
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
 * Strips embedded credentials and sensitive query parameters from a URL before
 * attaching it as source metadata or recording it in a demonstration event.
 */
export function sanitizeSourceUrl(rawUrl: string): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) {
    return '';
  }
  try {
    const parsed = new URL(trimmed);
    parsed.username = '';
    parsed.password = '';
    for (const key of Array.from(parsed.searchParams.keys())) {
      if (SENSITIVE_QUERY_PARAM_RE.test(key)) {
        parsed.searchParams.set(key, '[REDACTED]');
      }
    }
    return parsed.toString();
  } catch {
    return trimmed.replace(/([a-zA-Z][a-zA-Z0-9+.-]*:\/\/)([^/\s:@]+):([^/\s@]+)@/g, '$1[REDACTED]@');
  }
}
