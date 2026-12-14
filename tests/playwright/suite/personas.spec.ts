// Ticket: VER-PW-JOURNEYS
import fs from 'node:fs';
import {
  DEFAULT_FAKE_IDP_SLUG,
  ensurePersonaStorageState,
  expect,
  installPersonaBearerAuth,
  loadEdgeCaseUsers,
  loadSeededPersonas,
  readStorageStateAccessToken,
  test,
  type IdpUser,
} from '../fixtures/personas.js';
import { shouldIgnoreHTTPSErrors } from '../playwright.config.js';
import {
  attachCaseScreenshot,
  recordCaseMetadata,
  resolveTargetBaseURL,
} from './helpers.js';

const seededPersonas = loadSeededPersonas();
const edgeCaseUsers = loadEdgeCaseUsers();

const BOT_WRITE_ROLES = new Set(['owner', 'admin', 'member']);

async function probeSsoSignIn(
  page: import('@playwright/test').Page,
  targetBaseURL: string,
  user: IdpUser,
): Promise<{ status: number; finalUrl: string; bodyText: string; hasSessionCookie: boolean }> {
  const idpSlug = process.env.HUGO_FAKE_IDP_SLUG?.trim() || DEFAULT_FAKE_IDP_SLUG;
  const ssoUrl = new URL(`${targetBaseURL}/api/v1/auth/sso/start`);
  ssoUrl.searchParams.set('idp', idpSlug);
  ssoUrl.searchParams.set('return_to', `${targetBaseURL}/`);
  ssoUrl.searchParams.set('login_hint', user.email);

  await page.context().route('**/fake/idp/authorize*', async (route) => {
    const reqUrl = new URL(route.request().url());
    if (!reqUrl.searchParams.has('login_hint')) {
      reqUrl.searchParams.set('login_hint', user.email);
      await route.continue({ url: reqUrl.toString() });
      return;
    }
    await route.continue();
  });

  const resp = await page.goto(ssoUrl.toString(), { waitUntil: 'domcontentloaded' });
  const status = resp?.status() ?? 0;
  const bodyText = await page.evaluate(() => document.body?.innerText ?? '').catch(() => '');
  const cookies = await page.context().cookies();
  const hasSessionCookie = cookies.some(
    (c) => (c.name === 'hugo_refresh' || c.name === 'hugo_session') && c.value.length > 0,
  );
  return { status, finalUrl: page.url(), bodyText, hasSessionCookie };
}

test.describe('VER-PW-JOURNEYS: Personas sign-in suite', () => {
  test('VER-PW-JOURNEYS AC1: IdP catalog declares all 11 seeded personas and 3 edge-case users', async () => {
    expect(seededPersonas.map((p) => p.email)).toEqual(
      expect.arrayContaining([
        'owner@acme.test',
        'admin@acme.test',
        'member@acme.test',
        'viewer@acme.test',
        'approver@acme.test',
        'owner@globex.test',
        'admin@globex.test',
        'member@globex.test',
        'viewer@globex.test',
        'approver@globex.test',
        'operator@hugo.test',
      ]),
    );
    expect(seededPersonas).toHaveLength(11);
    expect(edgeCaseUsers.map((u) => u.email)).toEqual(
      expect.arrayContaining([
        'unverified@acme.test',
        'nogroups@acme.test',
        'multi@acme.test',
      ]),
    );
  });

  for (const persona of seededPersonas) {
    test(`VER-PW-JOURNEYS AC1 persona ${persona.email} (${persona.account}/${persona.role}) signs in via fake IdP`, async ({
      browser,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = resolveTargetBaseURL(baseURL);
      const caseId = `suite-persona-${persona.slug}`;
      const landingPath = persona.role === 'operator' ? '/operator' : '/';
      recordCaseMetadata(testInfo, caseId, persona.email, `${targetBaseURL}${landingPath}`);

      const signIn = await ensurePersonaStorageState(persona, {
        browser,
        baseURL: targetBaseURL,
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
        forceRefresh: process.env.PLAYWRIGHT_FORCE_LOGIN === '1',
      });
      expect(fs.existsSync(signIn.storageStatePath)).toBe(true);

      const context = await browser.newContext({
        baseURL: targetBaseURL,
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
        storageState: signIn.storageStatePath,
      });
      const accessToken =
        signIn.accessToken ||
        readStorageStateAccessToken(
          signIn.storageStatePath,
          new URL(targetBaseURL).origin,
        );
      await installPersonaBearerAuth(context, accessToken, targetBaseURL);
      const page = await context.newPage();
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      try {
        if (persona.role === 'operator') {
          // Operator has platform:* but no tenant bot:read -> `/` refuses with shell-forbidden, `/operator` is ready.
          await page.goto(`${targetBaseURL}/`, { waitUntil: 'domcontentloaded' });
          await expect(page.getByTestId('shell-forbidden')).toBeVisible();

          const opResp = await page.goto(`${targetBaseURL}/operator`, {
            waitUntil: 'domcontentloaded',
          });
          expect(opResp?.status() ?? 0).toBeLessThan(400);
          await expect(page.getByTestId('screen-operator')).toBeVisible();
          await expect(page.getByTestId('nav-operator')).toBeVisible();
          await expect(page.getByTestId('ui-version')).toBeVisible();
        } else {
          const resp = await page.goto(`${targetBaseURL}/`, {
            waitUntil: 'domcontentloaded',
          });
          expect(resp?.status() ?? 0).toBeLessThan(400);
          await expect(page.getByTestId('screen-roster')).toBeVisible();
          await expect(page.getByTestId('ui-version')).toBeVisible();
          await expect(page.getByTestId('shell-forbidden')).toHaveCount(0);
          await expect(page.getByTestId('nav-operator')).toHaveCount(0);

          if (BOT_WRITE_ROLES.has(persona.role)) {
            await expect(page.getByTestId('roster-new-bot')).toBeVisible();
          } else {
            await expect(page.getByTestId('roster-new-bot')).toHaveCount(0);
          }
        }

        recordCaseMetadata(testInfo, caseId, persona.email, page.url());
        expect(pageErrors).toEqual([]);
        await attachCaseScreenshot(page, testInfo, caseId);
      } finally {
        await context.close();
      }
    });
  }

  for (const edgeUser of edgeCaseUsers) {
    test(`VER-PW-JOURNEYS AC1 edge persona ${edgeUser.email} receives expected refusal or account chooser`, async ({
      browser,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = resolveTargetBaseURL(baseURL);
      const caseId = `suite-persona-edge-${edgeUser.slug}`;
      recordCaseMetadata(testInfo, caseId, edgeUser.email, `${targetBaseURL}/login`);

      const context = await browser.newContext({
        baseURL: targetBaseURL,
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      });
      const page = await context.newPage();
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      try {
        const probe = await probeSsoSignIn(page, targetBaseURL, edgeUser);

        if (!edgeUser.emailVerified || edgeUser.groups.length === 0) {
          // Unverified email or zero-group user MUST NOT receive a valid tenant roster session.
          const refusedAtCallback =
            probe.status === 401 ||
            probe.status === 403 ||
            probe.finalUrl.includes('/login');
          expect(
            refusedAtCallback || !probe.hasSessionCookie,
            `${edgeUser.email} must be refused at SSO callback or denied tenant access`,
          ).toBe(true);

          // Single non-leaking 401 body invariant (AUTH-TENANCY §4): never echo user email on refusal.
          if (probe.status === 401 || probe.status === 403) {
            expect(probe.bodyText.toLowerCase()).not.toContain(edgeUser.email.toLowerCase());
          }

          // Verify the web login screen renders clean refusal recovery UI (login-error-retry).
          if (!probe.finalUrl.includes('/login')) {
            await page.goto(`${targetBaseURL}/login?error=access_denied`, {
              waitUntil: 'domcontentloaded',
            });
          }
          await expect(page.getByTestId('screen-login')).toBeVisible();
          await expect(page.getByTestId('ui-version')).toBeVisible();
          if (page.url().includes('error=')) {
            await expect(page.getByTestId('login-error-retry')).toBeVisible();
          }
        } else if (probe.status === 401 || probe.status === 403) {
          // Unprovisioned multi-account edge user on the default 11-persona seeded stack:
          // must receive the single non-leaking 401/403 refusal without issuing a session cookie.
          expect(probe.hasSessionCookie).toBe(false);
          expect(probe.bodyText.toLowerCase()).not.toContain(edgeUser.email.toLowerCase());
        } else {
          // Provisioned multi-account user: lands on account chooser (`login-account-pick` / `login-account-id-input`) or directly on roster.
          const chooser = page.getByTestId('login-account-pick').first();
          const manualChooser = page.getByTestId('login-account-id-input');
          const roster = page.getByTestId('screen-roster');
          await expect(chooser.or(manualChooser).or(roster).first()).toBeVisible();

          if (await chooser.isVisible()) {
            await chooser.click();
            await expect(roster).toBeVisible();
          } else if (await manualChooser.isVisible()) {
            await manualChooser.fill('01J0000000000000000000ACME');
            await page.getByTestId('login-account-submit').click();
            await expect(roster).toBeVisible();
          }
          await expect(page.getByTestId('ui-version')).toBeVisible();
        }

        recordCaseMetadata(testInfo, caseId, edgeUser.email, page.url());
        expect(pageErrors).toEqual([]);
        await attachCaseScreenshot(page, testInfo, caseId);
      } finally {
        await context.close();
      }
    });
  }
});
