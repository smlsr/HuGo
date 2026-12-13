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

test.describe('WEB-SSO-PROVIDERS (S26 /portal/sso)', () => {
  test('AC5: owner@acme.test creates an OIDC provider without leaking secret_ref and tests connection', async ({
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
      caseId: 'WEB-SSO-PROVIDERS-owner',
      persona: owner.email,
      url: `${targetBaseURL}/portal/sso`,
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
      await page.goto(`${targetBaseURL}/portal/sso`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-sso')).toBeVisible();
      await expect(page.getByTestId('oidc-new')).toBeVisible();

      const slug = `okta-e2e-${Date.now().toString().slice(-4)}`;
      const secretRef = 'env:HUGO_E2E_NEVER_RENDERED_SECRET';
      await page.getByTestId('oidc-new').click();
      await expect(page.getByTestId('oidc-form-card')).toBeVisible();
      await page.getByTestId('oidc-idp').fill(slug);
      await page.getByTestId('oidc-issuer').fill(`${targetBaseURL}/fake/idp`);
      await page.getByTestId('oidc-client-id').fill('hugo-web');
      await page.getByTestId('oidc-secret-ref').fill(secretRef);
      await page.getByTestId('oidc-save').click();

      const row = page.locator('[data-testid="oidc-provider-row"]', { hasText: slug });
      await expect(row).toBeVisible();
      await expect(page.locator('body')).not.toContainText(secretRef);

      await row.getByTestId('oidc-test').click();
      await expect(page.getByTestId('oidc-test-result')).toBeVisible();
    } finally {
      await context.close();
    }
  });

  test('viewer@acme.test is denied access to SSO provider configuration', async ({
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
      caseId: 'WEB-SSO-PROVIDERS-viewer-gate',
      persona: viewer.email,
      url: `${targetBaseURL}/portal/sso`,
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
      await page.goto(`${targetBaseURL}/portal/sso`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-sso')).toBeVisible();
      await expect(page.getByTestId('shell-forbidden')).toBeVisible();
      await expect(page.getByTestId('oidc-new')).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
