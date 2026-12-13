import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  annotateCase,
  ensurePersonaStorageState,
  expect,
  loadSeededPersonas,
  test,
} from './fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from './playwright.config.js';

function readBaseVersionPrefix(): string {
  const here = path.dirname(fileURLToPath(import.meta.url));
  const versionPath = path.resolve(here, '../../VERSION');
  return fs.readFileSync(versionPath, 'utf8').trim();
}

function fivePartVersionPattern(baseVersion: string): RegExp {
  const escaped = baseVersion.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  return new RegExp(`^${escaped}\\.\\d+\\.(?:[0-9a-f]{9}|dev)$`);
}

test.describe('CAP-UI-VERSION-FOOTER: persistent version footer and About HuGo dialog', () => {
  test('TestAC1: /login, /, and /health display valid 5-part app-version-footer, ui-version, and internal About HuGo parity with API', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const baseVersion = readBaseVersionPrefix();
    const versionRe = fivePartVersionPattern(baseVersion);
    const owner = loadSeededPersonas().find((p) => p.email === 'owner@acme.test');
    expect(owner, 'owner@acme.test seeded persona must exist').toBeDefined();

    annotateCase(testInfo, {
      caseId: 'cap-ui-version-footer-ac1',
      persona: owner!.email,
      url: `${targetBaseURL}/login`,
      area: 'web',
    });

    let runningVersion = '';

    // 1. Public /login route renders persistent version footer and About HuGo dialog.
    const anonContext = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    try {
      const loginPage = await anonContext.newPage();
      const loginResp = await loginPage.goto(`${targetBaseURL}/login`, {
        waitUntil: 'domcontentloaded',
      });
      expect(loginResp).not.toBeNull();
      expect(loginResp!.status()).toBeLessThan(400);

      const footer = loginPage.getByTestId('app-version-footer');
      await expect(footer).toBeVisible();

      const uiVersionText = (await loginPage.getByTestId('ui-version').innerText()).trim();
      expect(uiVersionText.startsWith('v')).toBe(true);
      runningVersion = uiVersionText.slice(1);
      expect(runningVersion).toMatch(versionRe);

      // Verify live backend API /api/v1/healthz X-Hugo-Version matches running web UI version.
      const healthResp = await anonContext.request.get(`${targetBaseURL}/api/v1/healthz`);
      expect(healthResp.status()).toBe(200);
      const apiHeaderVersion = (healthResp.headers()['x-hugo-version'] ?? '').trim();
      expect(apiHeaderVersion).toMatch(versionRe);
      expect(apiHeaderVersion).toBe(runningVersion);

      await loginPage.getByTestId('about-dialog-open').click();
      await expect(loginPage.getByTestId('about-dialog')).toBeVisible();
      await expect(loginPage.getByTestId('about-dialog-version')).toHaveText(runningVersion);
      await expect(loginPage.getByTestId('about-dialog-api-version')).toContainText(apiHeaderVersion);
      await expect(loginPage.getByTestId('about-dialog-parity')).toHaveText('MATCH');
      await expect(loginPage.getByTestId('about-version-copy')).toBeVisible();

      await loginPage.getByTestId('about-open-health').click();
      await expect(loginPage.getByTestId('system-health-page')).toBeVisible();
    } finally {
      await anonContext.close();
    }

    // 2. Authenticated root route as owner@acme.test renders the same stamped footer.
    const signIn = await ensurePersonaStorageState(owner!, {
      browser,
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    const authContext = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      storageState: signIn.storageStatePath,
    });
    try {
      const page = await authContext.newPage();
      const resp = await page.goto(`${targetBaseURL}/`, {
        waitUntil: 'domcontentloaded',
      });
      expect(resp).not.toBeNull();
      expect(resp!.status()).toBeLessThan(400);

      await expect(page.getByTestId('app-version-footer')).toBeVisible();
      await expect(page.getByTestId('ui-version')).toHaveText(`v${runningVersion}`);
      await expect(page.getByTestId('about-dialog-open')).toBeVisible();
    } finally {
      await authContext.close();
    }
  });
});
