import { execFileSync } from 'node:child_process';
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

interface StampedBuildInfo {
  version: string;
  baseVersion: string;
  build: string;
  commit: string;
  shortHash: string;
  buildDate: string;
}

function resolveExpectedBuildInfo(): StampedBuildInfo {
  const here = path.dirname(fileURLToPath(import.meta.url));
  const scriptPath = path.resolve(here, '../../tooling/buildinfo.mjs');
  const raw = execFileSync(process.execPath, [scriptPath, '--json'], {
    encoding: 'utf8',
  });
  return JSON.parse(raw) as StampedBuildInfo;
}

test.describe('CAP-UI-VERSION-FOOTER: persistent version footer and About HuGo dialog', () => {
  test('TestAC1: /login, /, and /health display stamped app-version-footer, ui-version, and About HuGo parity dialog', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const expected = resolveExpectedBuildInfo();
    const owner = loadSeededPersonas().find((p) => p.email === 'owner@acme.test');
    expect(owner, 'owner@acme.test seeded persona must exist').toBeDefined();

    annotateCase(testInfo, {
      caseId: 'cap-ui-version-footer-ac1',
      persona: owner!.email,
      url: `${targetBaseURL}/login`,
      area: 'web',
    });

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
      await expect(loginPage.getByTestId('ui-version')).toHaveText(`v${expected.version}`);

      const healthResp = await anonContext.request.get(`${targetBaseURL}/api/v1/healthz`);
      expect(healthResp.status()).toBe(200);
      const apiHeaderVersion = healthResp.headers()['x-hugo-version'];
      expect(apiHeaderVersion).toBe(expected.version);

      await loginPage.getByTestId('about-dialog-open').click();
      await expect(loginPage.getByTestId('about-dialog')).toBeVisible();
      await expect(loginPage.getByTestId('about-dialog-version')).toHaveText(expected.version);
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
      await expect(page.getByTestId('ui-version')).toHaveText(`v${expected.version}`);
      await expect(page.getByTestId('about-dialog-open')).toBeVisible();
    } finally {
      await authContext.close();
    }
  });
});
