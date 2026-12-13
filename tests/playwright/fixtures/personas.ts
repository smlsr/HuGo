import crypto from 'node:crypto';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import {
  test as base,
  expect,
  request,
  type APIRequestContext,
  type Browser,
  type BrowserContext,
  type Page,
  type TestInfo,
} from '@playwright/test';
import YAML from 'yaml';
import {
  AUTH_DIR,
  REPO_ROOT,
  resolveBaseURL,
  shouldIgnoreHTTPSErrors,
} from '../playwright.config.js';

export type PersonaCategory = 'seeded' | 'edge_case';

export type PersonaRole =
  | 'owner'
  | 'admin'
  | 'member'
  | 'viewer'
  | 'approver'
  | 'operator'
  | 'none';

export interface IdpUser {
  sub: string;
  email: string;
  emailVerified: boolean;
  name: string;
  preferredUsername: string;
  account: string;
  accounts: string[];
  groups: string[];
  role: PersonaRole;
  slug: string;
  category: PersonaCategory;
  storageStatePath: string;
}

export type AuthFlowMode =
  | 'oidc-sso'
  | 'oidc-id-token-exchange'
  | 'fake-idp-pkce-dev-token';

export type SignInMode = 'cached' | AuthFlowMode;

export interface SignInResult {
  persona: IdpUser;
  storageStatePath: string;
  /** Real SSO-minted EdDSA access JWT obtained via `POST /api/v1/auth/refresh` (or fallback login). */
  accessToken?: string;
  mode: SignInMode;
  /** Underlying authentication mode that produced the storage state (preserved across cache reuse). */
  authMode: AuthFlowMode;
  reused: boolean;
  url: string;
}

export interface SignInOptions {
  browser: Browser;
  baseURL?: string;
  ignoreHTTPSErrors?: boolean;
  authDir?: string;
  usersFile?: string;
  forceRefresh?: boolean;
  clientID?: string;
  /** Seeded OIDC provider slug passed to /api/v1/auth/sso/start and /api/v1/auth/login (default: 'fake'). */
  idp?: string;
}

interface RawUsersYAML {
  default_audience?: string;
  users?: Array<{
    sub?: string;
    email?: string;
    email_verified?: boolean;
    name?: string;
    preferred_username?: string;
    account?: string;
    accounts?: string[];
    groups?: string[];
  }>;
}

interface OidcDiscovery {
  issuer: string;
  authorization_endpoint: string;
  token_endpoint: string;
  jwks_uri: string;
  userinfo_endpoint: string;
}

interface JwkKey {
  kty: string;
  use?: string;
  alg?: string;
  kid?: string;
  n?: string;
  e?: string;
}

interface JwksResponse {
  keys: JwkKey[];
}

interface TokenEndpointResponse {
  access_token: string;
  token_type: string;
  expires_in: number;
  id_token: string;
  scope?: string;
}

interface IdTokenPayload {
  iss: string;
  sub: string;
  aud: string;
  exp: number;
  iat: number;
  nonce?: string;
  email: string;
  email_verified: boolean;
  name?: string;
  groups?: string[];
}

interface UserInfoPayload {
  sub: string;
  email: string;
  email_verified: boolean;
  name?: string;
  groups?: string[];
}

interface StoredPersonaMeta {
  sub: string;
  email: string;
  name: string;
  account: string;
  role: PersonaRole;
  groups: string[];
  issuer: string;
  exp: number;
  mode: AuthFlowMode;
}

interface StoredStorageState {
  cookies?: Array<{
    name: string;
    value: string;
    domain: string;
    path: string;
    expires: number;
  }>;
  origins?: Array<{
    origin: string;
    localStorage?: Array<{ name: string; value: string }>;
  }>;
}

export const DEFAULT_USERS_FILE = path.join(
  REPO_ROOT,
  'fixtures',
  'data',
  'idp',
  'users.yaml',
);

export const DEFAULT_FAKE_IDP_SLUG = 'fake';

const GROUP_ROLE_MAP: Record<string, PersonaRole> = {
  'hugo-owners': 'owner',
  'hugo-admins': 'admin',
  'hugo-members': 'member',
  'hugo-viewers': 'viewer',
  'hugo-approvers': 'approver',
  'hugo-operators': 'operator',
};

export function personaSlug(email: string): string {
  const [local = 'user', domain = 'test'] = email.trim().toLowerCase().split('@');
  const domainHead = domain.split('.')[0] || domain;
  return `${local}-${domainHead}`.replace(/[^a-z0-9-]+/g, '-');
}

function deriveRole(groups: string[]): PersonaRole {
  for (const group of groups) {
    const mapped = GROUP_ROLE_MAP[group];
    if (mapped) {
      return mapped;
    }
  }
  return 'none';
}

function deriveCategory(
  emailVerified: boolean,
  groups: string[],
  accounts: string[],
): PersonaCategory {
  if (!emailVerified || groups.length === 0 || accounts.length > 1) {
    return 'edge_case';
  }
  return 'seeded';
}

export function storageStatePathFor(
  personaOrEmail: IdpUser | string,
  authDir: string = AUTH_DIR,
): string {
  const slug =
    typeof personaOrEmail === 'string'
      ? personaSlug(personaOrEmail)
      : personaOrEmail.slug;
  return path.join(authDir, `${slug}.json`);
}

export function loadIdpCatalog(
  usersFile: string = DEFAULT_USERS_FILE,
  authDir: string = AUTH_DIR,
): { defaultAudience: string; users: IdpUser[] } {
  const rawText = fs.readFileSync(usersFile, 'utf8');
  const parsed = YAML.parse(rawText) as RawUsersYAML | null;
  if (!parsed || !Array.isArray(parsed.users) || parsed.users.length === 0) {
    throw new Error(`No users found in IdP fixture file: ${usersFile}`);
  }

  const defaultAudience = parsed.default_audience?.trim() || 'hugo-web';
  const users: IdpUser[] = parsed.users.map((entry, idx) => {
    const sub = entry.sub?.trim() || '';
    const email = entry.email?.trim().toLowerCase() || '';
    if (!sub || !email) {
      throw new Error(`Invalid IdP user entry at index ${idx} in ${usersFile}`);
    }
    const emailVerified = Boolean(entry.email_verified);
    const groups = Array.isArray(entry.groups)
      ? entry.groups.map((g) => String(g).trim()).filter(Boolean)
      : [];
    const accounts = Array.isArray(entry.accounts)
      ? entry.accounts.map((a) => String(a).trim()).filter(Boolean)
      : [];
    const account = entry.account?.trim() || accounts[0] || 'acme';
    const slug = personaSlug(email);
    return {
      sub,
      email,
      emailVerified,
      name: entry.name?.trim() || email,
      preferredUsername: entry.preferred_username?.trim() || email,
      account,
      accounts,
      groups,
      role: deriveRole(groups),
      slug,
      category: deriveCategory(emailVerified, groups, accounts),
      storageStatePath: path.join(authDir, `${slug}.json`),
    };
  });

  return { defaultAudience, users };
}

export function loadIdpUsers(
  usersFile: string = DEFAULT_USERS_FILE,
  authDir: string = AUTH_DIR,
): IdpUser[] {
  return loadIdpCatalog(usersFile, authDir).users;
}

export function loadSeededPersonas(
  usersFile: string = DEFAULT_USERS_FILE,
  authDir: string = AUTH_DIR,
): IdpUser[] {
  return loadIdpUsers(usersFile, authDir).filter((u) => u.category === 'seeded');
}

export function loadEdgeCaseUsers(
  usersFile: string = DEFAULT_USERS_FILE,
  authDir: string = AUTH_DIR,
): IdpUser[] {
  return loadIdpUsers(usersFile, authDir).filter((u) => u.category === 'edge_case');
}

export function getPersona(
  emailOrSlug: string,
  usersFile: string = DEFAULT_USERS_FILE,
  authDir: string = AUTH_DIR,
): IdpUser {
  const needle = emailOrSlug.trim().toLowerCase();
  const found = loadIdpUsers(usersFile, authDir).find(
    (u) => u.email === needle || u.slug === needle || u.sub.toLowerCase() === needle,
  );
  if (!found) {
    throw new Error(`Unknown persona "${emailOrSlug}" in ${usersFile}`);
  }
  return found;
}

function base64UrlEncode(buf: Buffer): string {
  return buf.toString('base64url');
}

function sha256Base64Url(input: string): string {
  return crypto.createHash('sha256').update(input, 'utf8').digest('base64url');
}

function decodeJwtSegment<T>(segment: string): T {
  const jsonText = Buffer.from(segment, 'base64url').toString('utf8');
  return JSON.parse(jsonText) as T;
}

function verifyRs256IdToken(
  idToken: string,
  jwks: JwksResponse,
  expected: {
    issuer: string;
    audience: string;
    sub: string;
    email: string;
    nonce: string;
  },
): IdTokenPayload {
  const parts = idToken.split('.');
  if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
    throw new Error('Malformed id_token returned by fake IdP');
  }
  const [headerSeg, payloadSeg, sigSeg] = parts;
  const header = decodeJwtSegment<{ alg?: string; kid?: string }>(headerSeg);
  if (header.alg !== 'RS256') {
    throw new Error(`Unexpected id_token alg: ${String(header.alg)}`);
  }

  const matchedJwk = jwks.keys.find(
    (key) => key.kty === 'RSA' && (!header.kid || key.kid === header.kid),
  );
  if (!matchedJwk) {
    throw new Error('Matching RSA JWK not found in fake IdP JWKS response');
  }

  const publicKey = crypto.createPublicKey({
    key: matchedJwk as crypto.JsonWebKey,
    format: 'jwk',
  });
  const signingInput = Buffer.from(`${headerSeg}.${payloadSeg}`, 'utf8');
  const signature = Buffer.from(sigSeg, 'base64url');
  const valid = crypto.verify('RSA-SHA256', signingInput, publicKey, signature);
  if (!valid) {
    throw new Error('RS256 signature verification failed for id_token');
  }

  const claims = decodeJwtSegment<IdTokenPayload>(payloadSeg);
  const nowSec = Math.floor(Date.now() / 1000);
  if (claims.exp <= nowSec) {
    throw new Error('id_token returned by fake IdP is already expired');
  }
  if (claims.iss !== expected.issuer) {
    throw new Error(`id_token issuer mismatch: got ${claims.iss}, want ${expected.issuer}`);
  }
  if (claims.aud !== expected.audience) {
    throw new Error(`id_token audience mismatch: got ${claims.aud}, want ${expected.audience}`);
  }
  if (claims.sub !== expected.sub) {
    throw new Error(`id_token sub mismatch: got ${claims.sub}, want ${expected.sub}`);
  }
  if (claims.email.toLowerCase() !== expected.email.toLowerCase()) {
    throw new Error('id_token email claim does not match requested persona');
  }
  if (!claims.email_verified) {
    throw new Error('id_token email_verified must be true for seeded persona login');
  }
  if (claims.nonce !== expected.nonce) {
    throw new Error('id_token nonce mismatch');
  }
  return claims;
}

function readJwtExp(token: string): number | undefined {
  try {
    const parts = token.split('.');
    if (parts.length !== 3 || !parts[1]) {
      return undefined;
    }
    const payload = decodeJwtSegment<{ exp?: unknown }>(parts[1]);
    return typeof payload.exp === 'number' && Number.isFinite(payload.exp)
      ? payload.exp
      : undefined;
  } catch {
    return undefined;
  }
}

export function readStorageStateAccessToken(
  statePath: string,
  origin: string,
): string | undefined {
  if (!fs.existsSync(statePath)) {
    return undefined;
  }
  try {
    const raw = fs.readFileSync(statePath, 'utf8');
    const state = JSON.parse(raw) as StoredStorageState;
    const originEntry = state.origins?.find((o) => o.origin === origin);
    const token = originEntry?.localStorage?.find(
      (item) => item.name === 'hugo.auth.session',
    )?.value;
    return typeof token === 'string' && token.split('.').length === 3 ? token : undefined;
  } catch {
    return undefined;
  }
}

export async function exchangeRefreshForAccessToken(
  apiRequest: APIRequestContext,
  baseURL: string,
): Promise<{ status: number; accessToken: string }> {
  const target = baseURL.replace(/\/+$/, '');
  const resp = await apiRequest.post(`${target}/api/v1/auth/refresh`, {
    headers: {
      'Idempotency-Key': `pw-refresh-${crypto.randomUUID()}`,
    },
    data: {},
  });
  let accessToken = '';
  if (resp.status() === 200) {
    const body = (await resp.json()) as { access_token?: string; token?: string };
    accessToken = (body.access_token || body.token || '').trim();
  }
  return { status: resp.status(), accessToken };
}

const BEARER_BYPASS_PATHS = new Set<string>([
  '/api/v1/auth/refresh',
  '/api/v1/auth/login',
  '/api/v1/auth/sso/start',
  '/api/v1/auth/sso/callback',
  '/api/v1/auth/choose-account',
  '/api/v1/auth/logout',
  '/api/v1/auth/providers',
  '/api/v1/healthz',
]);

/**
 * Attaches the SSO-minted EdDSA `Authorization: Bearer` header to same-origin
 * `/api/v1/**` calls in Playwright browser contexts so parallel tests reusing
 * a persona's cached storageState do not replay the single-use `hugo_refresh`
 * rotation cookie (`AUTH-TENANCY.md`).
 */
export async function installPersonaBearerAuth(
  context: BrowserContext,
  accessToken: string | undefined,
  baseURL: string,
): Promise<void> {
  if (!accessToken) {
    return;
  }
  const targetOrigin = new URL(baseURL).origin;
  await context.route('**/api/v1/**', async (route) => {
    const req = route.request();
    let parsed: URL;
    try {
      parsed = new URL(req.url());
    } catch {
      await route.continue();
      return;
    }
    if (
      parsed.origin !== targetOrigin ||
      BEARER_BYPASS_PATHS.has(parsed.pathname)
    ) {
      await route.continue();
      return;
    }
    const headers = { ...req.headers() };
    const hasAuth = Object.keys(headers).some((k) => k.toLowerCase() === 'authorization');
    if (hasAuth) {
      await route.continue();
      return;
    }
    headers.authorization = `Bearer ${accessToken}`;
    await route.continue({ headers });
  });
}

function readValidCachedAuthMode(
  statePath: string,
  persona: IdpUser,
  origin: string,
): { authMode: AuthFlowMode; accessToken?: string } | null {
  if (!fs.existsSync(statePath)) {
    return null;
  }
  try {
    const raw = fs.readFileSync(statePath, 'utf8');
    const state = JSON.parse(raw) as StoredStorageState;
    const nowSec = Math.floor(Date.now() / 1000);
    const skewSec = 60;

    const sessionCookie =
      state.cookies?.find((c) => c.name === 'hugo_refresh' && c.value.length > 0) ??
      state.cookies?.find((c) => c.name === 'hugo_session' && c.value.length > 0);
    if (!sessionCookie) {
      return null;
    }
    if (sessionCookie.expires > 0 && sessionCookie.expires <= nowSec + skewSec) {
      return null;
    }

    const originEntry = state.origins?.find((o) => o.origin === origin);
    const storedPersonaRaw = originEntry?.localStorage?.find(
      (item) => item.name === 'hugo.auth.persona',
    )?.value;
    if (!storedPersonaRaw) {
      return null;
    }
    const storedPersona = JSON.parse(storedPersonaRaw) as Partial<StoredPersonaMeta>;
    if (storedPersona.email !== persona.email || storedPersona.sub !== persona.sub) {
      return null;
    }
    if (typeof storedPersona.exp === 'number' && storedPersona.exp <= nowSec + skewSec) {
      return null;
    }
    const authMode = storedPersona.mode;
    const resolvedMode: AuthFlowMode =
      authMode === 'oidc-sso' ||
      authMode === 'oidc-id-token-exchange' ||
      authMode === 'fake-idp-pkce-dev-token'
        ? authMode
        : 'fake-idp-pkce-dev-token';

    const cachedToken = originEntry?.localStorage?.find(
      (item) => item.name === 'hugo.auth.session',
    )?.value;
    const accessToken =
      typeof cachedToken === 'string' && cachedToken.split('.').length === 3
        ? cachedToken
        : undefined;
    if (resolvedMode === 'oidc-sso') {
      if (!accessToken) {
        return null;
      }
      const tokenExp = readJwtExp(accessToken);
      if (tokenExp !== undefined && tokenExp <= nowSec + skewSec) {
        return null;
      }
    }
    return { authMode: resolvedMode, accessToken };
  } catch {
    return null;
  }
}

function resolveHugoCliCommand(): { cmd: string; prefixArgs: string[] } {
  const explicit = process.env.HUGO_CLI_BIN?.trim();
  if (explicit && fs.existsSync(explicit)) {
    return { cmd: explicit, prefixArgs: [] };
  }

  const goOs = process.platform === 'darwin' ? 'darwin' : 'linux';
  const goArch = process.arch === 'arm64' ? 'arm64' : 'amd64';
  const built = path.join(REPO_ROOT, 'dist', `${goOs}_${goArch}`, 'hugo');
  if (fs.existsSync(built)) {
    return { cmd: built, prefixArgs: [] };
  }

  return { cmd: process.env.GO?.trim() || 'go', prefixArgs: ['run', './cmd/hugo'] };
}

function mintDevSessionToken(persona: IdpUser, baseURL: string): string {
  const { cmd, prefixArgs } = resolveHugoCliCommand();
  const env: NodeJS.ProcessEnv = {
    ...process.env,
    HUGO_ENV: (process.env.HUGO_ENV ?? 'local').trim() || 'local',
    HUGO_BASE_URL: baseURL,
  };
  const stdout = execFileSync(
    cmd,
    [
      ...prefixArgs,
      'dev',
      'token',
      '--user',
      persona.email,
      '--account',
      persona.account,
      '--ttl',
      '15m',
    ],
    {
      cwd: REPO_ROOT,
      env,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'pipe'],
    },
  );
  const token = stdout.trim();
  if (!token || token.split('.').length !== 3) {
    throw new Error('hugo dev token did not emit a valid JWT');
  }
  return token;
}

function rewriteEndpointToBase(endpoint: string, baseURL: string): string {
  const base = new URL(baseURL);
  const parsed = new URL(endpoint);
  return `${base.origin}${parsed.pathname}${parsed.search}`;
}

function writeFileAtomically(targetPath: string, contents: string): void {
  fs.mkdirSync(path.dirname(targetPath), { recursive: true });
  const tmpPath = `${targetPath}.tmp.${process.pid}.${crypto.randomBytes(4).toString('hex')}`;
  fs.writeFileSync(tmpPath, contents, { mode: 0o600 });
  fs.renameSync(tmpPath, targetPath);
}

function isBackendUnavailableStatus(status: number): boolean {
  return status === 404 || status === 501 || status === 502 || status === 503;
}

async function readSanitizedErrorDetail(resp: { text(): Promise<string> }): Promise<string> {
  try {
    const raw = (await resp.text()).trim();
    if (!raw) {
      return '';
    }
    const parsed = JSON.parse(raw) as { code?: string; title?: string; detail?: string };
    const parts = [parsed.code, parsed.title, parsed.detail].filter(
      (v): v is string => typeof v === 'string' && v.trim().length > 0,
    );
    if (parts.length > 0) {
      return ` (${parts.join(': ').slice(0, 200)})`;
    }
  } catch {
    // Non-JSON body; omit raw HTML/body content to avoid leaking secrets or noisy markup.
  }
  return '';
}

function isUsableUrl(raw: string | undefined): raw is string {
  if (!raw) {
    return false;
  }
  const trimmed = raw.trim();
  return trimmed.length > 0 && trimmed !== 'about:blank';
}

/**
 * Signs in one seeded persona through the fake OIDC IdP once and saves
 * Playwright storage state under `tests/playwright/.auth/<slug>.json`.
 *
 * When `/api/v1/auth/sso/start` (AUTH-START-CB) is live, uses the full browser
 * SSO redirect flow (`idp=fake&return_to=<baseURL>/&login_hint=<email>`) and
 * persists persona metadata alongside session cookies so the storage state is
 * cached cleanly across tests. Prior to AUTH-START-CB (404/501/502/503),
 * executes the complete PKCE S256 authorization code + token + JWKS RS256
 * verification + userinfo flow against `/fake/idp`, probes `POST /api/v1/auth/login`
 * with `{auth_type: 'sso', idp, id_token, nonce, account}`, and falls back to
 * `hugo dev token` when AUTH-LOGIN-CHOOSER is not yet wired.
 */
export async function ensurePersonaStorageState(
  persona: IdpUser,
  options: SignInOptions,
): Promise<SignInResult> {
  const baseURL = (options.baseURL || resolveBaseURL()).replace(/\/+$/, '');
  const origin = new URL(baseURL).origin;
  const ignoreHTTPSErrors = options.ignoreHTTPSErrors ?? shouldIgnoreHTTPSErrors();
  const authDir = options.authDir || AUTH_DIR;
  const statePath = storageStatePathFor(persona, authDir);
  const idpSlug =
    options.idp?.trim() || process.env.HUGO_FAKE_IDP_SLUG?.trim() || DEFAULT_FAKE_IDP_SLUG;

  if (!options.forceRefresh) {
    const cached = readValidCachedAuthMode(statePath, persona, origin);
    if (cached) {
      return {
        persona,
        storageStatePath: statePath,
        accessToken: cached.accessToken,
        mode: 'cached',
        authMode: cached.authMode,
        reused: true,
        url: `${baseURL}/`,
      };
    }
  }

  fs.mkdirSync(authDir, { recursive: true });

  const catalog = loadIdpCatalog(options.usersFile || DEFAULT_USERS_FILE, authDir);
  const clientID = options.clientID || catalog.defaultAudience || 'hugo-web';

  const apiCtx = await request.newContext({
    baseURL,
    ignoreHTTPSErrors,
  });

  try {
    // Step 1: Verify fake IdP OIDC discovery through the ingress.
    const discoveryURL = `${baseURL}/fake/idp/.well-known/openid-configuration`;
    const discoveryResp = await apiCtx.get(discoveryURL);
    if (discoveryResp.status() !== 200) {
      throw new Error(
        `OIDC discovery failed at ${discoveryURL}: HTTP ${discoveryResp.status()}`,
      );
    }
    const discovery = (await discoveryResp.json()) as OidcDiscovery;
    if (
      !discovery.issuer ||
      !discovery.authorization_endpoint ||
      !discovery.token_endpoint ||
      !discovery.jwks_uri ||
      !discovery.userinfo_endpoint
    ) {
      throw new Error('OIDC discovery response missing required endpoints');
    }

    // Step 2: Check whether server-side SSO start (AUTH-START-CB) is live.
    // Contract (AUTH-START-CB AC-5 / SEED-CORE 050-oidc.yaml):
    // GET /api/v1/auth/sso/start?idp=fake&return_to=<baseURL>/&login_hint=<email>
    const returnTo = `${baseURL}/`;
    const ssoStartURL = new URL(`${baseURL}/api/v1/auth/sso/start`);
    ssoStartURL.searchParams.set('idp', idpSlug);
    ssoStartURL.searchParams.set('return_to', returnTo);
    ssoStartURL.searchParams.set('login_hint', persona.email);

    const ssoProbe = await apiCtx.get(ssoStartURL.toString(), { maxRedirects: 0 });
    const ssoStatus = ssoProbe.status();
    const ssoLocation = ssoProbe.headers()['location'];

    if ((ssoStatus === 302 || ssoStatus === 303) && ssoLocation) {
      const context = await options.browser.newContext({
        baseURL,
        ignoreHTTPSErrors,
      });
      try {
        await context.route('**/fake/idp/authorize*', async (route) => {
          const reqUrl = new URL(route.request().url());
          if (!reqUrl.searchParams.has('login_hint')) {
            reqUrl.searchParams.set('login_hint', persona.email);
            await route.continue({ url: reqUrl.toString() });
            return;
          }
          await route.continue();
        });
        const page = await context.newPage();
        let capturedAccessToken = '';
        let refreshDone: Promise<void> = Promise.resolve();
        page.on('response', (response) => {
          if (
            response.request().method() === 'POST' &&
            response.url().startsWith(`${baseURL}/api/v1/auth/refresh`) &&
            response.status() === 200
          ) {
            refreshDone = response
              .json()
              .then((body: { access_token?: string; token?: string }) => {
                const tok = (body?.access_token || body?.token || '').trim();
                if (tok.split('.').length === 3) {
                  capturedAccessToken = tok;
                }
              })
              .catch(() => {});
          }
        });

        const resp = await page.goto(ssoStartURL.toString(), {
          waitUntil: 'domcontentloaded',
        });
        if (!resp || resp.status() >= 400) {
          throw new Error(
            `Live SSO flow failed with HTTP ${resp ? resp.status() : 'no-response'}`,
          );
        }
        // Wait for the SPA's initial auth bootstrap (`GET /api/v1/me` -> 401 -> `POST /api/v1/auth/refresh`)
        // to settle so we never race against it on the single-use `hugo_refresh` cookie.
        await page.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {});
        await refreshDone;

        // Ensure page is on our app origin before writing persona cache metadata to localStorage.
        if (!isUsableUrl(page.url()) || new URL(page.url()).origin !== origin) {
          const homeResp = await page.goto(returnTo, { waitUntil: 'domcontentloaded' });
          if (!homeResp || homeResp.status() >= 400) {
            throw new Error(
              `Opening ${returnTo} after SSO callback failed with HTTP ${homeResp ? homeResp.status() : 'no-response'}`,
            );
          }
          await page.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {});
          await refreshDone;
        }

        if (!capturedAccessToken) {
          const exchanged = await exchangeRefreshForAccessToken(context.request, baseURL);
          if (exchanged.status !== 200 || !exchanged.accessToken) {
            throw new Error(
              `Exchanging hugo_refresh cookie at POST /api/v1/auth/refresh failed: HTTP ${exchanged.status}`,
            );
          }
          capturedAccessToken = exchanged.accessToken;
        }

        const cookies = await context.cookies([baseURL, `${baseURL}/api/v1/auth`]);
        const sessionCookie =
          cookies.find((c) => c.name === 'hugo_refresh' && c.value.length > 0) ??
          cookies.find((c) => c.name === 'hugo_session' && c.value.length > 0);
        if (!sessionCookie) {
          throw new Error(
            `Live SSO flow completed without setting hugo_refresh or hugo_session cookie on ${baseURL}`,
          );
        }
        const nowSec = Math.floor(Date.now() / 1000);
        const tokenExp = readJwtExp(capturedAccessToken);
        const defaultExp = nowSec + 15 * 60;
        const expiresSec =
          tokenExp && tokenExp > nowSec + 60
            ? Math.floor(tokenExp)
            : sessionCookie.expires > nowSec + 60
              ? Math.floor(sessionCookie.expires)
              : defaultExp;

        const personaMeta: StoredPersonaMeta = {
          sub: persona.sub,
          email: persona.email,
          name: persona.name,
          account: persona.account,
          role: persona.role,
          groups: persona.groups,
          issuer: discovery.issuer,
          exp: expiresSec,
          mode: 'oidc-sso',
        };
        await page.evaluate(
          ({ meta, session }) => {
            window.localStorage.setItem('hugo.auth.session', session);
            window.localStorage.setItem('hugo.auth.persona', JSON.stringify(meta));
            window.localStorage.setItem('hugo.auth.mode', meta.mode);
          },
          { meta: personaMeta, session: capturedAccessToken },
        );

        const state = await context.storageState();
        writeFileAtomically(statePath, JSON.stringify(state, null, 2));
        return {
          persona,
          storageStatePath: statePath,
          accessToken: capturedAccessToken,
          mode: 'oidc-sso',
          authMode: 'oidc-sso',
          reused: false,
          url: page.url(),
        };
      } finally {
        await context.close();
      }
    }

    if (!isBackendUnavailableStatus(ssoStatus)) {
      const detail = await readSanitizedErrorDetail(ssoProbe);
      throw new Error(
        `Unexpected response from GET /api/v1/auth/sso/start: HTTP ${ssoStatus}${detail}`,
      );
    }

    // Step 3: Execute full PKCE S256 authorization code flow against /fake/idp.
    const codeVerifier = base64UrlEncode(crypto.randomBytes(32));
    const codeChallenge = sha256Base64Url(codeVerifier);
    const stateParam = base64UrlEncode(crypto.randomBytes(16));
    const nonceParam = base64UrlEncode(crypto.randomBytes(16));
    const redirectURI = `${baseURL}/api/v1/auth/sso/callback`;

    const authorizeURL = new URL(
      rewriteEndpointToBase(discovery.authorization_endpoint, baseURL),
    );
    authorizeURL.searchParams.set('response_type', 'code');
    authorizeURL.searchParams.set('client_id', clientID);
    authorizeURL.searchParams.set('redirect_uri', redirectURI);
    authorizeURL.searchParams.set('scope', 'openid profile email groups');
    authorizeURL.searchParams.set('state', stateParam);
    authorizeURL.searchParams.set('nonce', nonceParam);
    authorizeURL.searchParams.set('code_challenge', codeChallenge);
    authorizeURL.searchParams.set('code_challenge_method', 'S256');
    authorizeURL.searchParams.set('login_hint', persona.email);

    const authResp = await apiCtx.get(authorizeURL.toString(), { maxRedirects: 0 });
    if (authResp.status() !== 302) {
      throw new Error(`Fake IdP /authorize expected 302, got HTTP ${authResp.status()}`);
    }
    const redirectLocation = authResp.headers()['location'];
    if (!redirectLocation) {
      throw new Error('Fake IdP /authorize response missing Location header');
    }
    const callbackURL = new URL(redirectLocation, baseURL);
    const oauthErr = callbackURL.searchParams.get('error');
    if (oauthErr) {
      throw new Error(`Fake IdP /authorize returned OAuth error: ${oauthErr}`);
    }
    if (callbackURL.searchParams.get('state') !== stateParam) {
      throw new Error('Fake IdP /authorize returned mismatched state parameter');
    }
    const authCode = callbackURL.searchParams.get('code');
    if (!authCode) {
      throw new Error('Fake IdP /authorize redirect missing authorization code');
    }

    // Step 4: Exchange single-use authorization code + PKCE code_verifier at /token.
    const tokenURL = rewriteEndpointToBase(discovery.token_endpoint, baseURL);
    const tokenResp = await apiCtx.post(tokenURL, {
      form: {
        grant_type: 'authorization_code',
        code: authCode,
        redirect_uri: redirectURI,
        client_id: clientID,
        code_verifier: codeVerifier,
      },
    });
    if (tokenResp.status() !== 200) {
      throw new Error(`Fake IdP /token exchange failed: HTTP ${tokenResp.status()}`);
    }
    const tokenBody = (await tokenResp.json()) as TokenEndpointResponse;
    if (!tokenBody.id_token || !tokenBody.access_token) {
      throw new Error('Fake IdP /token response missing id_token or access_token');
    }

    // Step 5: Verify RS256 id_token (including exact nonce) against /jwks and validate /userinfo.
    const jwksURL = rewriteEndpointToBase(discovery.jwks_uri, baseURL);
    const jwksResp = await apiCtx.get(jwksURL);
    if (jwksResp.status() !== 200) {
      throw new Error(`Fake IdP /jwks fetch failed: HTTP ${jwksResp.status()}`);
    }
    const jwks = (await jwksResp.json()) as JwksResponse;
    const idClaims = verifyRs256IdToken(tokenBody.id_token, jwks, {
      issuer: discovery.issuer,
      audience: clientID,
      sub: persona.sub,
      email: persona.email,
      nonce: nonceParam,
    });

    const userinfoURL = rewriteEndpointToBase(discovery.userinfo_endpoint, baseURL);
    const userinfoResp = await apiCtx.get(userinfoURL, {
      headers: { Authorization: `Bearer ${tokenBody.access_token}` },
    });
    if (userinfoResp.status() !== 200) {
      throw new Error(`Fake IdP /userinfo failed: HTTP ${userinfoResp.status()}`);
    }
    const userinfo = (await userinfoResp.json()) as UserInfoPayload;
    if (userinfo.sub !== persona.sub || userinfo.email.toLowerCase() !== persona.email) {
      throw new Error('Fake IdP /userinfo payload does not match persona');
    }

    // Step 6: Exchange id_token with POST /api/v1/auth/login if live (AUTH-LOGIN-CHOOSER),
    // sending the exact contract payload {auth_type: 'sso', idp, id_token, nonce, account}.
    let sessionToken = '';
    let authMode: AuthFlowMode = 'fake-idp-pkce-dev-token';
    const loginResp = await apiCtx.post(`${baseURL}/api/v1/auth/login`, {
      headers: {
        'Idempotency-Key': `verify-login-${persona.slug}-${nonceParam}`,
      },
      data: {
        auth_type: 'sso',
        idp: idpSlug,
        id_token: tokenBody.id_token,
        nonce: nonceParam,
        account: persona.account,
      },
    });
    if (loginResp.status() === 200) {
      const loginData = (await loginResp.json()) as {
        access_token?: string;
        token?: string;
      };
      if (loginData.access_token || loginData.token) {
        sessionToken = loginData.access_token || loginData.token || '';
        authMode = 'oidc-id-token-exchange';
      }
    } else if (!isBackendUnavailableStatus(loginResp.status())) {
      const detail = await readSanitizedErrorDetail(loginResp);
      throw new Error(
        `Unexpected response from POST /api/v1/auth/login: HTTP ${loginResp.status()}${detail}`,
      );
    }

    if (!sessionToken) {
      sessionToken = mintDevSessionToken(persona, baseURL);
    }

    // Step 7: Seed browser storage state on baseURL and persist atomically under .auth/.
    const context = await options.browser.newContext({
      baseURL,
      ignoreHTTPSErrors,
    });
    try {
      const parsedBase = new URL(baseURL);
      const expiresSec = Math.floor(Date.now() / 1000) + 15 * 60;
      await context.addCookies([
        {
          name: 'hugo_session',
          value: sessionToken,
          domain: parsedBase.hostname,
          path: '/',
          httpOnly: true,
          secure: parsedBase.protocol === 'https:',
          sameSite: 'Lax',
          expires: expiresSec,
        },
      ]);

      const page = await context.newPage();
      const navResp = await page.goto(returnTo, { waitUntil: 'domcontentloaded' });
      if (!navResp || navResp.status() >= 400) {
        throw new Error(
          `Opening ${returnTo} failed with HTTP ${navResp ? navResp.status() : 'no-response'}`,
        );
      }

      const personaMeta: StoredPersonaMeta = {
        sub: idClaims.sub,
        email: persona.email,
        name: persona.name,
        account: persona.account,
        role: persona.role,
        groups: persona.groups,
        issuer: idClaims.iss,
        exp: expiresSec,
        mode: authMode,
      };
      await page.evaluate(
        ({ session, idToken, meta }) => {
          window.localStorage.setItem('hugo.auth.session', session);
          window.localStorage.setItem('hugo.auth.id_token', idToken);
          window.localStorage.setItem('hugo.auth.persona', JSON.stringify(meta));
          window.localStorage.setItem('hugo.auth.mode', meta.mode);
        },
        {
          session: sessionToken,
          idToken: tokenBody.id_token,
          meta: personaMeta,
        },
      );

      const state = await context.storageState();
      writeFileAtomically(statePath, JSON.stringify(state, null, 2));
      return {
        persona,
        storageStatePath: statePath,
        accessToken: sessionToken,
        mode: authMode,
        authMode,
        reused: false,
        url: page.url(),
      };
    } finally {
      await context.close();
    }
  } finally {
    await apiCtx.dispose();
  }
}

export function annotateCase(
  testInfo: TestInfo,
  details: {
    caseId?: string;
    persona?: string;
    url?: string;
    area?: string;
  },
): void {
  const pushOrUpdate = (type: string, description: string | undefined): void => {
    if (!description) {
      return;
    }
    const existing = testInfo.annotations.find((a) => a.type === type);
    if (existing) {
      existing.description = description;
    } else {
      testInfo.annotations.push({ type, description });
    }
  };
  pushOrUpdate('case_id', details.caseId);
  pushOrUpdate('persona', details.persona);

  if (isUsableUrl(details.url)) {
    pushOrUpdate('url', details.url);
  }

  if (details.area) {
    pushOrUpdate('area', details.area);
  } else if (!testInfo.annotations.some((a) => a.type === 'area')) {
    pushOrUpdate('area', 'web');
  }
}

export interface PersonaFixtures {
  personaEmail: string;
  persona: IdpUser;
  personaStorageState: string;
  personaPage: Page;
}

export const test = base.extend<PersonaFixtures>({
  personaEmail: ['owner@acme.test', { option: true }],

  persona: async ({ personaEmail }, use) => {
    await use(getPersona(personaEmail));
  },

  personaStorageState: async ({ browser, persona, baseURL }, use) => {
    const result = await ensurePersonaStorageState(persona, {
      browser,
      baseURL,
    });
    await use(result.storageStatePath);
  },

  personaPage: async (
    { browser, persona, personaStorageState, baseURL },
    use,
    testInfo,
  ) => {
    const resolvedBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const context = await browser.newContext({
      baseURL: resolvedBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      storageState: personaStorageState,
    });
    const accessToken = readStorageStateAccessToken(
      personaStorageState,
      new URL(resolvedBaseURL).origin,
    );
    await installPersonaBearerAuth(context, accessToken, resolvedBaseURL);
    const page = await context.newPage();
    try {
      await use(page);
    } finally {
      const existingCaseId = testInfo.annotations.find((a) => a.type === 'case_id')?.description;
      const existingPersona = testInfo.annotations.find((a) => a.type === 'persona')?.description;
      const existingUrl = testInfo.annotations.find((a) => a.type === 'url')?.description;
      const existingArea = testInfo.annotations.find((a) => a.type === 'area')?.description;

      const pageUrl = page.isClosed() ? '' : page.url();
      const resolvedUrl = isUsableUrl(existingUrl)
        ? existingUrl
        : isUsableUrl(pageUrl)
          ? pageUrl
          : baseURL || resolveBaseURL();

      annotateCase(testInfo, {
        caseId:
          existingCaseId ||
          `${path.basename(testInfo.file)}::${testInfo.title}`,
        persona: existingPersona || persona.email,
        url: resolvedUrl,
        area: existingArea || 'web',
      });
      const hasScreenshot = testInfo.attachments.some((a) =>
        a.contentType.startsWith('image/'),
      );
      if (!hasScreenshot && !page.isClosed()) {
        try {
          const shotPath = testInfo.outputPath('screenshot.png');
          await page.screenshot({ path: shotPath, fullPage: true });
          await testInfo.attach('screenshot', {
            path: shotPath,
            contentType: 'image/png',
          });
        } catch {
          // Ignore screenshot capture errors if the page crashed before rendering.
        }
      }
      await context.close();
    }
  },
});

export { expect };
