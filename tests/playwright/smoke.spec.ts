import fs from 'node:fs';
import {
  annotateCase,
  ensurePersonaStorageState,
  expect,
  loadEdgeCaseUsers,
  loadSeededPersonas,
  newPersonaContext,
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

      const signIn = await ensurePersonaStorageState(persona, {
        browser,
        baseURL: targetBaseURL,
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
        forceRefresh: process.env.PLAYWRIGHT_FORCE_LOGIN === '1',
      });

      expect(fs.existsSync(signIn.storageStatePath)).toBe(true);

      const context = await newPersonaContext(browser, signIn.storageStatePath, {
        baseURL: targetBaseURL,
        ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      });
      const pageErrors: string[] = [];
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

        if (signIn.authMode === 'oidc-sso') {
          const meResp = await context.request.get(`${targetBaseURL}/api/v1/me`);
          expect(meResp.status()).toBe(200);
          const me = (await meResp.json()) as { email?: string };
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
        await context.close();
      }
    });
  }
});
