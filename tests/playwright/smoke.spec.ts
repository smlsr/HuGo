import fs from 'node:fs';
import {
  annotateCase,
  ensurePersonaStorageState,
  exchangeRefreshForAccessToken,
  expect,
  installPersonaBearerAuth,
  loadEdgeCaseUsers,
  loadSeededPersonas,
  newPersonaContext,
  readStorageStateAccessToken,
  readStoredSessionToken,
  test,
} from './fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from './playwright.config.js';

const seededPersonas = loadSeededPersonas();
const edgeCaseUsers = loadEdgeCaseUsers();

test.describe('smoke: seeded persona login through fake IdP', () => {
  test.beforeAll(() => {
    expect(seededPersonas.length).toBeGreaterThanOrEqual(11);
    expect(edgeCaseUsers.length).toBeGreaterThanOrEqual(1);
  });

  for (const persona of seededPersonas) {
    test(`login ${persona.email} (${persona.account}/${persona.role})`, async ({
      browser,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      const caseId = `smoke-login-${persona.slug}`;
      annotateCase(testInfo, {
        caseId,
        persona: persona.email,
        url: `${targetBaseURL}/`,
        area: 'web',
      });

      let signIn = await ensurePersonaStorageState(persona, {
        browser,
        baseURL: targetBaseURL,
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
        forceRefresh: process.env.PLAYWRIGHT_FORCE_LOGIN === '1',
      });

      expect(fs.existsSync(signIn.storageStatePath)).toBe(true);

      let context = await newPersonaContext(browser, signIn.storageStatePath, {
        baseURL: targetBaseURL,
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      });
      const pageErrors: string[] = [];

      try {
        let accessToken =
          signIn.accessToken ||
          readStorageStateAccessToken(
            signIn.storageStatePath,
            new URL(targetBaseURL).origin,
          );

        if (signIn.authMode === 'oidc-sso') {
          let cookies = await context.cookies([
            targetBaseURL,
            `${targetBaseURL}/api/v1/auth`,
          ]);
          let refreshCookie = cookies.find(
            (c) => c.name === 'hugo_refresh' && c.value.length > 0,
          );

          if (!accessToken && refreshCookie) {
            const exchanged = await exchangeRefreshForAccessToken(
              context.request,
              targetBaseURL,
            );
            if (exchanged.status === 200 && exchanged.accessToken) {
              accessToken = exchanged.accessToken;
            }
          }

          let meResp = accessToken
            ? await context.request.get(`${targetBaseURL}/api/v1/me`, {
                headers: {
                  Authorization: `Bearer ${accessToken}`,
                },
              })
            : null;

          // If cached storageState predates a DB reset or key rotation, re-run live OIDC SSO + refresh once.
          if ((!refreshCookie || !meResp || meResp.status() !== 200) && signIn.reused) {
            await context.close();
            signIn = await ensurePersonaStorageState(persona, {
              browser,
              baseURL: targetBaseURL,
              ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
              forceRefresh: true,
            });
            context = await browser.newContext({
              baseURL: targetBaseURL,
              ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
              storageState: signIn.storageStatePath,
            });
            accessToken =
              signIn.accessToken ||
              readStorageStateAccessToken(
                signIn.storageStatePath,
                new URL(targetBaseURL).origin,
              );
            cookies = await context.cookies([
              targetBaseURL,
              `${targetBaseURL}/api/v1/auth`,
            ]);
            refreshCookie = cookies.find(
              (c) => c.name === 'hugo_refresh' && c.value.length > 0,
            );
            meResp = await context.request.get(`${targetBaseURL}/api/v1/me`, {
              headers: {
                Authorization: `Bearer ${accessToken}`,
              },
            });
          }

          expect(
            refreshCookie,
            'oidc-sso login must set HttpOnly hugo_refresh cookie',
          ).toBeTruthy();
          expect(refreshCookie!.httpOnly).toBe(true);
          expect(
            accessToken,
            'oidc-sso login must yield a Bearer access token',
          ).toBeTruthy();
          if (!accessToken) {
            throw new Error('oidc-sso login returned no Bearer access token');
          }
          expect(accessToken.split('.').length).toBe(3);
          expect(meResp, 'GET /api/v1/me response should exist').not.toBeNull();
          expect(meResp!.status()).toBe(200);
          const me = (await meResp!.json()) as { email?: string };
          expect(me.email?.toLowerCase()).toBe(persona.email);
        } else if (signIn.authMode === 'dev-token') {
          const storedToken = readStoredSessionToken(signIn.storageStatePath, targetBaseURL);
          expect(storedToken?.token).toBeTruthy();
          const meResp = await context.request.get(`${targetBaseURL}/api/v1/me`, {
            headers: { Authorization: `Bearer ${storedToken!.token}` },
          });
          expect(meResp.status()).toBe(200);
          const me = (await meResp.json()) as { email?: string };
          expect(me.email?.toLowerCase()).toBe(persona.email);
        }

        await installPersonaBearerAuth(context, accessToken, targetBaseURL);
        const page = await context.newPage();
        page.on('pageerror', (err) => pageErrors.push(err.message));

        try {
          const response = await page.goto(`${targetBaseURL}/`, {
            waitUntil: 'domcontentloaded',
          });
          expect(response, 'root page response should exist').not.toBeNull();
          expect(response!.status()).toBeLessThan(400);

          annotateCase(testInfo, {
            caseId,
            persona: persona.email,
            url: page.url(),
            area: 'web',
          });

          const storedRaw = await page.evaluate(() =>
            window.localStorage.getItem('hugo.auth.persona'),
          );
          expect(
            storedRaw,
            'persisted persona metadata should exist in storageState',
          ).toBeTruthy();
          const stored = JSON.parse(storedRaw!) as {
            email: string;
            sub: string;
            account: string;
            role: string;
            mode?: string;
          };
          expect(stored.email).toBe(persona.email);
          expect(stored.sub).toBe(persona.sub);
          expect(stored.account).toBe(persona.account);
          expect(stored.role).toBe(persona.role);

          expect(pageErrors).toEqual([]);
        } finally {
          if (!page.isClosed()) {
            try {
              const screenshotPath = testInfo.outputPath(`${caseId}.png`);
              await page.screenshot({ path: screenshotPath, fullPage: true });
              await testInfo.attach('screenshot', {
                path: screenshotPath,
                contentType: 'image/png',
              });
            } catch {
              // Ignore screenshot capture failures if the page closed unexpectedly.
            }
          }
        }
      } finally {
        await context.close();
      }
    });
  }
});
