import {
  annotateCase,
  ensurePersonaStorageState,
  expect,
  getPersona,
  installPersonaBearerAuth,
  readStorageStateAccessToken,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from '../playwright.config.js';

test.describe('WEB-PUBLISHER (S28 /portal/publisher)', () => {
  test('AC5: owner@acme.test sees seeded acme publisher, keys, versions, and publisher controls', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const owner = getPersona('owner@acme.test');
    const signIn = await ensurePersonaStorageState(owner, {
      browser,
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });

    annotateCase(testInfo, {
      caseId: 'WEB-PUBLISHER-owner',
      persona: owner.email,
      url: `${targetBaseURL}/portal/publisher`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      storageState: signIn.storageStatePath,
    });
    await installPersonaBearerAuth(
      context,
      signIn.accessToken ??
        readStorageStateAccessToken(signIn.storageStatePath, new URL(targetBaseURL).origin),
      targetBaseURL,
    );
    const page = await context.newPage();

    try {
      await page.goto(`${targetBaseURL}/portal/publisher`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-publisher')).toBeVisible();
      await expect(page.getByTestId('publisher-claim')).toBeVisible();
      await expect(page.getByTestId('publisher-profile-card')).toContainText('acme');
      await expect(page.getByTestId('publisher-key-add')).toBeVisible();
      await expect(page.getByTestId('publish-upload')).toBeVisible();
      await expect(page.getByTestId('version-revoke').first()).toBeVisible();
    } finally {
      await context.close();
    }
  });

  test('viewer@acme.test sees read-only publisher view without admin or write actions', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const viewer = getPersona('viewer@acme.test');
    const signIn = await ensurePersonaStorageState(viewer, {
      browser,
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });

    annotateCase(testInfo, {
      caseId: 'WEB-PUBLISHER-viewer-gate',
      persona: viewer.email,
      url: `${targetBaseURL}/portal/publisher`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      storageState: signIn.storageStatePath,
    });
    await installPersonaBearerAuth(
      context,
      signIn.accessToken ??
        readStorageStateAccessToken(signIn.storageStatePath, new URL(targetBaseURL).origin),
      targetBaseURL,
    );
    const page = await context.newPage();

    try {
      await page.goto(`${targetBaseURL}/portal/publisher`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-publisher')).toBeVisible();
      await expect(page.getByTestId('publisher-claim')).toHaveCount(0);
      await expect(page.getByTestId('publisher-key-add')).toHaveCount(0);
      await expect(page.getByTestId('publish-upload')).toHaveCount(0);
      await expect(page.getByTestId('version-revoke')).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
