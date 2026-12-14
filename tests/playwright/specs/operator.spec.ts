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

test.describe('WEB-OPERATOR (S29 /operator + CR-012 + CR-009)', () => {
  test('AC5: operator@hugo.test manages fleet, plans, overrides, SKU rate cards, client version policy, and connector directory', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const operator = getPersona('operator@hugo.test');
    const signIn = await ensurePersonaStorageState(operator, {
      browser,
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });

    annotateCase(testInfo, {
      caseId: 'WEB-OPERATOR-operator',
      persona: operator.email,
      url: `${targetBaseURL}/operator`,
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
      await page.goto(`${targetBaseURL}/operator`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-operator')).toBeVisible();
      await expect(page.getByTestId('operator-fleet-card')).toBeVisible();

      // Base controls: plan-save & override-save.
      await expect(page.getByTestId('plan-save')).toBeVisible();
      await expect(page.getByTestId('override-save')).toBeVisible();

      // CR-012 SKU price_list control.
      await expect(page.getByTestId('sku-price-save')).toBeVisible();

      // CR-009 client version policy & known connector directory controls.
      await expect(page.getByTestId('operator-force-update-toggle')).toBeVisible();
      await expect(page.getByTestId('operator-min-version-save')).toBeVisible();
      await expect(page.getByTestId('operator-directory-save')).toBeVisible();
    } finally {
      await context.close();
    }
  });

  test('viewer@acme.test is denied access to Operator console', async ({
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
      caseId: 'WEB-OPERATOR-viewer-gate',
      persona: viewer.email,
      url: `${targetBaseURL}/operator`,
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
      await page.goto(`${targetBaseURL}/operator`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-operator')).toBeVisible();
      await expect(page.getByTestId('shell-forbidden')).toBeVisible();
      await expect(page.getByTestId('plan-save')).toHaveCount(0);
      await expect(page.getByTestId('sku-price-save')).toHaveCount(0);
      await expect(page.getByTestId('operator-min-version-save')).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
