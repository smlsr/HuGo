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

test.describe('WEB-POLICIES (S27 /portal/policies)', () => {
  test('AC5: owner@acme.test saves a CEL rule and dry-runs a sample action', async ({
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
      caseId: 'WEB-POLICIES-owner',
      persona: owner.email,
      url: `${targetBaseURL}/portal/policies`,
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
      await page.goto(`${targetBaseURL}/portal/policies`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-policies')).toBeVisible();
      await expect(page.getByTestId('policy-save')).toBeVisible();
      await expect(page.getByTestId('policy-test')).toBeVisible();

      const ruleId = `org.e2e.send.${Date.now().toString().slice(-4)}`;
      await page.getByTestId('policy-rule-id').fill(ruleId);
      await page.getByTestId('policy-when-cel').fill('action.kind == "send"');
      await page.getByTestId('policy-then').selectOption('ask');
      await page.getByTestId('policy-save').click();
      await expect(page.getByTestId('policy-save-banner')).toContainText(ruleId);

      await page.getByTestId('policy-test-kind').selectOption('send');
      await page.getByTestId('policy-test').click();
      await expect(page.getByTestId('policy-test-result')).toBeVisible();
      await expect(page.getByTestId('policy-test-matched-rule')).toBeVisible();
    } finally {
      await context.close();
    }
  });

  test('viewer@acme.test sees read-only policies without save or test controls', async ({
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
      caseId: 'WEB-POLICIES-viewer-gate',
      persona: viewer.email,
      url: `${targetBaseURL}/portal/policies`,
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
      await page.goto(`${targetBaseURL}/portal/policies`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-policies')).toBeVisible();
      await expect(page.getByTestId('policy-save')).toHaveCount(0);
      await expect(page.getByTestId('policy-test')).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
