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
  type BrowserContextOptions,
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
  | 'password-login'
  | 'oidc-id-token-exchange'
  | 'fake-idp-pkce-dev-token'
  | 'dev-token';

export type RequestedAuthMode = 'auto' | 'fake-idp' | 'dev-token';

export type SignInMode = 'cached' | AuthFlowMode;

const DEV_TOKEN_ALLOWED_ENVS = new Set(['', 'local', 'ci', 'dev']);

export function resolveAuthMode(env: NodeJS.ProcessEnv = process.env): RequestedAuthMode {
  const raw = (env.HUGO_AUTH_MODE ?? 'auto').trim().toLowerCase();
  if (raw === '' || raw === 'auto') {
    return 'auto';
  }
  if (raw === 'dev-token' || raw === 'fake-idp') {
    return raw;
  }
  throw new Error(
    `Invalid HUGO_AUTH_MODE "${raw}": expected one of auto, fake-idp, dev-token`,
  );
}

export function isDevTokenEnvAllowed(env: NodeJS.ProcessEnv = process.env): boolean {
  const hugoEnv = (env.HUGO_ENV ?? 'local').trim().toLowerCase();
  return DEV_TOKEN_ALLOWED_ENVS.has(hugoEnv);
}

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
  /** Authentication strategy override (defaults to HUGO_AUTH_MODE or 'auto'). */
  authMode?: RequestedAuthMode;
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

function readJwtExpSec(token: string): number | null {
  const parts = token.split('.');
  if (parts.length !== 3 || !parts[1]) {
    return null;
  }
  try {
    const claims = decodeJwtSegment<{ exp?: number }>(parts[1]);
    return typeof claims.exp === 'number' && Number.isFinite(claims.exp)
      ? Math.floor(claims.exp)
      : null;
  } catch {
    return null;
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
    const token =
      originEntry?.localStorage?.find((item) => item.name === 'hugo.auth.access_token')?.value ||
      originEntry?.localStorage?.find((item) => item.name === 'hugo.auth.session')?.value;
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

export function readValidCachedAuthMode(
  statePath: string,
  persona: IdpUser,
  origin: string,
  requestedMode: RequestedAuthMode = 'auto',
): AuthFlowMode | null {
  if (!fs.existsSync(statePath)) {
    return null;
  }
  try {
    const raw = fs.readFileSync(statePath, 'utf8');
    const state = JSON.parse(raw) as StoredStorageState;
    const nowSec = Math.floor(Date.now() / 1000);
    const skewSec = 60;

    const refreshCookie = state.cookies?.find((c) => c.name === 'hugo_refresh');
    if (refreshCookie && refreshCookie.expires > 0 && refreshCookie.expires <= nowSec + skewSec) {
      return null;
    }

    const sessionCookie = state.cookies?.find((c) => c.name === 'hugo_session');
    if (sessionCookie && sessionCookie.expires > 0 && sessionCookie.expires <= nowSec + skewSec) {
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
    if (authMode === 'oidc-sso') {
      const cachedSession = originEntry?.localStorage
        ?.find((item) => item.name === 'hugo.auth.session')
        ?.value?.trim();
      if (cachedSession && cachedSession.split('.').length === 3) {
        const tokenExp = readJwtExpSec(cachedSession);
        if (tokenExp !== null && tokenExp <= nowSec + skewSec) {
          return null;
        }
      }
    }
    if (authMode === 'password-login') {
      // Stateless `password-login` cache must NEVER persist single-use `hugo_refresh`
      // cookies (which would trigger `ErrRefreshReplay` on reuse) and must hold a
      // non-expired backend-minted bearer JWT.
      if (refreshCookie) {
        return null;
      }
      const cachedAccessToken =
        originEntry?.localStorage
          ?.find((item) => item.name === 'hugo.auth.access_token')
          ?.value?.trim() ||
        originEntry?.localStorage
          ?.find((item) => item.name === 'hugo.auth.session')
          ?.value?.trim() ||
        '';
      if (!cachedAccessToken) {
        return null;
      }
      const tokenExp = readJwtExpSec(cachedAccessToken);
      if (tokenExp !== null && tokenExp <= nowSec + skewSec) {
        return null;
      }
    }
    if (
      authMode !== 'oidc-sso' &&
      authMode !== 'password-login' &&
      authMode !== 'oidc-id-token-exchange' &&
      authMode !== 'fake-idp-pkce-dev-token' &&
      authMode !== 'dev-token'
    ) {
      return requestedMode === 'dev-token' ? null : 'fake-idp-pkce-dev-token';
    }
    if (
      requestedMode === 'dev-token' &&
      authMode !== 'dev-token' &&
      authMode !== 'password-login'
    ) {
      return null;
    }
    if (
      requestedMode === 'fake-idp' &&
      (authMode === 'dev-token' || authMode === 'password-login')
    ) {
      return null;
    }
    return authMode;
  } catch {
    return null;
  }
}

export function readStoredSessionToken(
  statePath: string,
  baseURL: string = resolveBaseURL(),
): { token: string; mode: AuthFlowMode | null } | null {
  if (!fs.existsSync(statePath)) {
    return null;
  }
  try {
    const origin = new URL(baseURL).origin;
    const state = JSON.parse(fs.readFileSync(statePath, 'utf8')) as StoredStorageState;
    const originEntry = state.origins?.find((o) => o.origin === origin);
    const accessToken = originEntry?.localStorage
      ?.find((item) => item.name === 'hugo.auth.access_token')
      ?.value?.trim();
    const lsToken = originEntry?.localStorage
      ?.find((item) => item.name === 'hugo.auth.session')
      ?.value?.trim();
    const rawMode = originEntry?.localStorage
      ?.find((item) => item.name === 'hugo.auth.mode')
      ?.value?.trim();
    const cookieToken = state.cookies?.find((c) => c.name === 'hugo_session')?.value?.trim();
    const token = accessToken || lsToken || cookieToken || '';
    if (!token) {
      return null;
    }
    const tokenExp = readJwtExpSec(token);
    if (tokenExp !== null && tokenExp <= Math.floor(Date.now() / 1000) + 30) {
      return null;
    }
    const mode: AuthFlowMode | null =
      rawMode === 'oidc-sso' ||
      rawMode === 'password-login' ||
      rawMode === 'oidc-id-token-exchange' ||
      rawMode === 'fake-idp-pkce-dev-token' ||
      rawMode === 'dev-token'
        ? rawMode
        : null;
    return { token, mode };
  } catch {
    return null;
  }
}

/**
 * Attaches a strictly same-origin request interceptor on `context` that:
 * 1. Injects `Authorization: Bearer <token>` on `/api/*` and `/scim/*` calls
 *    when no `authorization` header is already present.
 * 2. Fulfills same-origin `POST /api/v1/auth/refresh` with `{ access_token }`
 *    so `dev-token` sessions (which have no server-issued `HttpOnly`
 *    `hugo_refresh` cookie) never hit an unexpected `401` redirect to `/login`.
 */
export async function attachBearerAuthRoute(
  context: BrowserContext,
  baseURL: string,
  token: string,
): Promise<void> {
  const baseOrigin = new URL(baseURL).origin;
  const bearerHeader = `Bearer ${token}`;
  await context.route('**/*', async (route) => {
    const req = route.request();
    let reqUrl: URL;
    try {
      reqUrl = new URL(req.url());
    } catch {
      await route.continue();
      return;
    }
    if (reqUrl.origin !== baseOrigin) {
      await route.continue();
      return;
    }
    if (req.method().toUpperCase() === 'POST' && reqUrl.pathname === '/api/v1/auth/refresh') {
      const tokenExp = readJwtExpSec(token);
      const remainingSec =
        tokenExp !== null
          ? Math.max(60, tokenExp - Math.floor(Date.now() / 1000))
          : 15 * 60;
      await route.fulfill({
        status: 200,
        headers: {
          'content-type': 'application/json',
          'cache-control': 'no-store',
        },
        body: JSON.stringify({
          access_token: token,
          token_type: 'Bearer',
          expires_in: remainingSec,
        }),
      });
      return;
    }
    const isSameOriginApi =
      reqUrl.pathname.startsWith('/api/') || reqUrl.pathname.startsWith('/scim/');
    if (!isSameOriginApi) {
      await route.continue();
      return;
    }
    const headers = req.headers();
    if (headers['authorization']) {
      await route.continue();
      return;
    }
    await route.continue({
      headers: {
        ...headers,
        authorization: bearerHeader,
      },
    });
  });
}

/**
 * Attaches `attachBearerAuthRoute` when a persona storage state carries a
 * stateless bearer JWT (`dev-token`, `password-login`, or token-exchange).
 * Both `'dev-token'` and `'password-login'` omit `hugo_refresh` from
 * `storageState.cookies` and authenticate every browser context statelessly via
 * the cached JWT for its ~14-minute lifetime — avoiding both single-use
 * `ErrRefreshReplay` revocations and repeated `/password/login` 429 rate limits.
 *
 * NOTE: Neither the Go API nor the React SPA reads `hugo_session` cookies or
 * `localStorage['hugo.auth.access_token']` / `localStorage['hugo.auth.session']`.
 * In bearer modes (`dev-token` / `password-login`), always open contexts via
 * `newPersonaContext` / `personaPage` (or call `attachDevTokenAuthRoute`).
 */
export async function attachDevTokenAuthRoute(
  context: BrowserContext,
  baseURL: string,
  storageStatePath: string,
): Promise<string | null> {
  const stored = readStoredSessionToken(storageStatePath, baseURL);
  if (!stored || stored.mode === 'oidc-sso') {
    return null;
  }
  await attachBearerAuthRoute(context, baseURL, stored.token);
  return stored.token;
}

export async function newPersonaContext(
  browser: Browser,
  storageStatePath: string,
  options: Omit<BrowserContextOptions, 'storageState'> = {},
): Promise<BrowserContext> {
  const targetBaseURL = (options.baseURL || resolveBaseURL()).replace(/\/+$/, '');
  const context = await browser.newContext({
    ...options,
    baseURL: targetBaseURL,
    ignoreHTTPSErrors: options.ignoreHTTPSErrors ?? shouldIgnoreHTTPSErrors(),
    storageState: storageStatePath,
  });
  await attachDevTokenAuthRoute(context, targetBaseURL, storageStatePath);
  return context;
}

function resolveHugoCliCommand(): { cmd: string; prefixArgs: string[] } {
  const explicit = process.env.HUGO_BIN?.trim() || process.env.HUGO_CLI_BIN?.trim();
  if (explicit && fs.existsSync(explicit)) {
    return { cmd: explicit, prefixArgs: [] };
  }

  const distDirect = path.join(REPO_ROOT, 'dist', 'hugo');
  if (fs.existsSync(distDirect)) {
    return { cmd: distDirect, prefixArgs: [] };
  }

  const goOs = process.platform === 'darwin' ? 'darwin' : 'linux';
  const goArch = process.arch === 'arm64' ? 'arm64' : 'amd64';
  const built = path.join(REPO_ROOT, 'dist', `${goOs}_${goArch}`, 'hugo');
  if (fs.existsSync(built)) {
    return { cmd: built, prefixArgs: [] };
  }

  return { cmd: process.env.GO?.trim() || 'go', prefixArgs: ['run', './cmd/hugo'] };
}

function readMatchingEnvBearerToken(persona: IdpUser): string | null {
  const raw = process.env.HUGO_DEV_BEARER_TOKEN?.trim() || '';
  if (!raw) {
    return null;
  }
  const parts = raw.split('.');
  if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
    throw new Error('HUGO_DEV_BEARER_TOKEN is set but is not a valid 3-part JWT');
  }
  try {
    const payload = decodeJwtSegment<{ email?: string; exp?: number }>(parts[1]);
    const nowSec = Math.floor(Date.now() / 1000);
    if (typeof payload.exp === 'number' && payload.exp <= nowSec + 30) {
      return null;
    }
    if (
      typeof payload.email === 'string' &&
      payload.email.trim() !== '' &&
      payload.email.trim().toLowerCase() !== persona.email.toLowerCase()
    ) {
      return null;
    }
    return raw;
  } catch {
    return null;
  }
}

function resolvePasswordLoginCredentials(
  persona: IdpUser,
): { identifier: string; password: string; source: 'test-password' | 'bootstrap-admin' } | null {
  const testPassword = process.env.HUGO_TEST_PASSWORD?.trim() || '';
  if (testPassword) {
    return {
      identifier: persona.email,
      password: testPassword,
      source: 'test-password',
    };
  }
  const adminPassword = process.env.HUGO_BOOTSTRAP_ADMIN_PASSWORD?.trim() || '';
  if (!adminPassword) {
    return null;
  }
  const adminEmail = (process.env.HUGO_BOOTSTRAP_ADMIN_EMAIL ?? '').trim().toLowerCase();
  const adminIdentifier = (process.env.HUGO_BOOTSTRAP_ADMIN_IDENTIFIER ?? 'admin')
    .trim()
    .toLowerCase();
  const personaEmail = persona.email.trim().toLowerCase();
  const personaUsername = persona.preferredUsername.trim().toLowerCase();
  const matchesBootstrapAdmin =
    (adminEmail !== '' && personaEmail === adminEmail) ||
    (adminIdentifier !== '' &&
      (personaEmail === adminIdentifier || personaUsername === adminIdentifier));
  if (!matchesBootstrapAdmin) {
    return null;
  }
  return {
    identifier: adminEmail || adminIdentifier || persona.email,
    password: adminPassword,
    source: 'bootstrap-admin',
  };
}

function mintDevSessionToken(persona: IdpUser, baseURL: string): string {
  if (!isDevTokenEnvAllowed()) {
    throw new Error(
      `Refusing dev-token minting in HUGO_ENV="${process.env.HUGO_ENV ?? ''}" (allowed only in local, ci, dev)`,
    );
  }
  const envBearer = readMatchingEnvBearerToken(persona);
  if (envBearer) {
    return envBearer;
  }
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
/**
 * Builds a persona storage state when running in `dev-token` mode (or when
 * `/fake/idp` is absent in `auto` mode).
 *
 * 1. If password credentials matching `persona` are provided
 *    (`HUGO_TEST_PASSWORD`, or `HUGO_BOOTSTRAP_ADMIN_PASSWORD` when `persona`
 *    is the bootstrap admin), authenticates once via `POST /api/v1/auth/password/login`,
 *    extracts the backend-minted 15-minute JWT `access_token`, and persists a
 *    stateless `storageState` with `cookies: []` (stripping single-use
 *    `hugo_refresh` so `ErrRefreshReplay` is impossible) to the shared
 *    `statePath`. Subsequent tests reuse that cached JWT for ~14 minutes (at
 *    most one password login per persona per window — avoiding `429` rate limits).
 * 2. Otherwise (`HUGO_DEV_BEARER_TOKEN` or `hugo dev token`), attaches
 *    `attachBearerAuthRoute` BEFORE `page.goto` so `/api/*` carries
 *    `Authorization: Bearer <token>` and `POST /api/v1/auth/refresh` never
 *    returns a `401` redirecting to `/login`.
 */
async function ensureDevTokenStorageState(
  persona: IdpUser,
  options: {
    browser: Browser;
    baseURL: string;
    ignoreHTTPSErrors: boolean;
    statePath: string;
  },
): Promise<SignInResult> {
  const { browser, baseURL, ignoreHTTPSErrors, statePath } = options;
  const returnTo = `${baseURL}/`;
  const parsedBase = new URL(baseURL);

  const passwordCreds = resolvePasswordLoginCredentials(persona);
  if (passwordCreds) {
    const pwContext = await browser.newContext({
      baseURL,
      ignoreHTTPSErrors,
    });
    try {
      const loginResp = await pwContext.request.post(
        `${baseURL}/api/v1/auth/password/login`,
        {
          headers: {
            Origin: parsedBase.origin,
            'Content-Type': 'application/json',
          },
          data: {
            identifier: passwordCreds.identifier,
            password: passwordCreds.password,
          },
        },
      );
      if (loginResp.status() === 200) {
        const loginBody = (await loginResp.json().catch(() => null)) as {
          access_token?: string;
          accessToken?: string;
          token?: string;
        } | null;
        let accessToken =
          loginBody?.access_token?.trim() ||
          loginBody?.accessToken?.trim() ||
          loginBody?.token?.trim() ||
          '';
        if (!accessToken) {
          // If the server returned only the HttpOnly `hugo_refresh` cookie,
          // exchange it once here to obtain a stateless JWT before discarding
          // all cookies from the cached `storageState`.
          const refreshResp = await pwContext.request.post(
            `${baseURL}/api/v1/auth/refresh`,
            {
              headers: {
                Origin: parsedBase.origin,
                'Content-Type': 'application/json',
              },
              data: {},
            },
          );
          if (refreshResp.status() === 200) {
            const refreshBody = (await refreshResp.json().catch(() => null)) as {
              access_token?: string;
              accessToken?: string;
              token?: string;
            } | null;
            accessToken =
              refreshBody?.access_token?.trim() ||
              refreshBody?.accessToken?.trim() ||
              refreshBody?.token?.trim() ||
              '';
          }
        }
        if (!accessToken) {
          throw new Error(
            `Password login for ${persona.email} returned HTTP 200 without an access_token`,
          );
        }

        const nowSec = Math.floor(Date.now() / 1000);
        const jwtExp = readJwtExpSec(accessToken);
        const expiresSec = jwtExp !== null ? jwtExp : nowSec + 15 * 60;
        const personaMeta: StoredPersonaMeta = {
          sub: persona.sub,
          email: persona.email,
          name: persona.name,
          account: persona.account,
          role: persona.role,
          groups: persona.groups,
          issuer: baseURL,
          exp: expiresSec,
          mode: 'password-login',
        };
        // Persist a stateless `storageState` with `cookies: []` (stripping
        // single-use `hugo_refresh` so cached reuse across tests/contexts can
        // never trigger `ErrRefreshReplay` or exhaust password login rate limits).
        const state: StoredStorageState = {
          cookies: [],
          origins: [
            {
              origin: parsedBase.origin,
              localStorage: [
                { name: 'hugo.auth.access_token', value: accessToken },
                { name: 'hugo.auth.session', value: accessToken },
                { name: 'hugo.auth.persona', value: JSON.stringify(personaMeta) },
                { name: 'hugo.auth.mode', value: personaMeta.mode },
              ],
            },
          ],
        };
        writeFileAtomically(statePath, JSON.stringify(state, null, 2));
        return {
          persona,
          storageStatePath: statePath,
          mode: 'password-login',
          authMode: 'password-login',
          reused: false,
          url: returnTo,
        };
      }
      const canFallbackToDevToken =
        isBackendUnavailableStatus(loginResp.status()) ||
        (passwordCreds.source === 'test-password' &&
          loginResp.status() === 401 &&
          isDevTokenEnvAllowed());
      if (!canFallbackToDevToken) {
        const detail = await readSanitizedErrorDetail(loginResp);
        throw new Error(
          `Password login failed for ${persona.email}: HTTP ${loginResp.status()}${detail}`,
        );
      }
    } finally {
      await pwContext.close();
    }
  }

  const sessionToken = mintDevSessionToken(persona, baseURL);
  const context = await browser.newContext({
    baseURL,
    ignoreHTTPSErrors,
  });
  try {
    const nowSec = Math.floor(Date.now() / 1000);
    const jwtExp = readJwtExpSec(sessionToken);
    const expiresSec = jwtExp !== null ? jwtExp : nowSec + 15 * 60;
    await attachBearerAuthRoute(context, baseURL, sessionToken);

    const page = await context.newPage();
    const navResp = await page.goto(returnTo, { waitUntil: 'domcontentloaded' });
    if (!navResp || navResp.status() >= 400) {
      throw new Error(
        `Opening ${returnTo} for dev-token storage state failed with HTTP ${navResp ? navResp.status() : 'no-response'}`,
      );
    }

    const personaMeta: StoredPersonaMeta = {
      sub: persona.sub,
      email: persona.email,
      name: persona.name,
      account: persona.account,
      role: persona.role,
      groups: persona.groups,
      issuer: baseURL,
      exp: expiresSec,
      mode: 'dev-token',
    };
    await page.evaluate(
      ({ session, meta }) => {
        window.localStorage.setItem('hugo.auth.access_token', session);
        window.localStorage.setItem('hugo.auth.session', session);
        window.localStorage.setItem('hugo.auth.persona', JSON.stringify(meta));
        window.localStorage.setItem('hugo.auth.mode', meta.mode);
      },
      { session: sessionToken, meta: personaMeta },
    );

    const state = await context.storageState();
    writeFileAtomically(statePath, JSON.stringify(state, null, 2));
    return {
      persona,
      storageStatePath: statePath,
      mode: 'dev-token',
      authMode: 'dev-token',
      reused: false,
      url: page.url(),
    };
  } finally {
    await context.close();
  }
}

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
  const requestedMode = options.authMode ?? resolveAuthMode();

  if (!options.forceRefresh) {
    const cachedAuthMode = readValidCachedAuthMode(statePath, persona, origin, requestedMode);
    if (cachedAuthMode) {
      return {
        persona,
        storageStatePath: statePath,
        accessToken: readStorageStateAccessToken(statePath, origin),
        mode: 'cached',
        authMode: cachedAuthMode,
        reused: true,
        url: `${baseURL}/`,
      };
    }
  }

  fs.mkdirSync(authDir, { recursive: true });

  if (requestedMode === 'dev-token') {
    return ensureDevTokenStorageState(persona, {
      browser: options.browser,
      baseURL,
      ignoreHTTPSErrors,
      statePath,
    });
  }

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
      if (
        requestedMode === 'auto' &&
        isBackendUnavailableStatus(discoveryResp.status()) &&
        isDevTokenEnvAllowed()
      ) {
        return ensureDevTokenStorageState(persona, {
          browser: options.browser,
          baseURL,
          ignoreHTTPSErrors,
          statePath,
        });
      }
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

        const cookies = await context.cookies([
          origin,
          `${origin}/api/v1/auth`,
          `${origin}/api/v1/auth/refresh`,
        ]);
        const sessionCookie =
          cookies.find((c) => c.name === 'hugo_refresh' && c.value.length > 0) ??
          cookies.find((c) => c.name === 'hugo_session' && c.value.length > 0);
        if (!sessionCookie) {
          throw new Error(
            `Live SSO flow completed without setting hugo_refresh or hugo_session cookie on ${baseURL}`,
          );
        }
        const nowSec = Math.floor(Date.now() / 1000);
        const tokenExp = readJwtExpSec(capturedAccessToken);
        const defaultExp = nowSec + 15 * 60;
        const expiresSec =
          tokenExp !== null && tokenExp > nowSec + 60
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
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const context = await newPersonaContext(browser, personaStorageState, {
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    const stored = readStoredSessionToken(personaStorageState, targetBaseURL);
    if (!stored || stored.mode === 'oidc-sso') {
      const accessToken = readStorageStateAccessToken(
        personaStorageState,
        new URL(targetBaseURL).origin,
      );
      await installPersonaBearerAuth(context, accessToken, targetBaseURL);
    }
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
