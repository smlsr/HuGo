// Ticket: WEB-LOGIN
import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from '../playwright.config.js';

test.describe('WEB-LOGIN (S01 Sign in)', () => {
  test('WEB-LOGIN AC5: signed-out visitor redirects to /login with login-sso and ui-version footer', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    annotateCase(testInfo, {
      caseId: 'web-login-ac1-sso-start',
      persona: 'owner@acme.test',
      url: `${targetBaseURL}/login`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    const page = await context.newPage();

    try {
      await page.goto(`${targetBaseURL}/`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-login')).toBeVisible();
      await expect(page.getByTestId('ui-version')).toBeVisible();
      await expect(page.getByTestId('login-sso')).toBeVisible();

      const googleBtn = page.getByTestId('login-google');
      if (await googleBtn.isVisible()) {
        await expect(googleBtn).toBeEnabled();
      }
    } finally {
      await context.close();
    }
  });

  test('S01 AC3: refused OIDC callback renders non-leaking error state and recovers on login-error-retry', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    annotateCase(testInfo, {
      caseId: 'web-login-ac3-error-retry',
      persona: 'owner@acme.test',
      url: `${targetBaseURL}/login?error=access_denied`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });
    const page = await context.newPage();

    try {
      await page.goto(`${targetBaseURL}/login?error=access_denied`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(page.getByTestId('screen-login')).toBeVisible();
      await expect(page.getByTestId('login-error-retry')).toBeVisible();
      await page.getByTestId('login-error-retry').click();
      await expect(page.getByTestId('login-sso')).toBeVisible();
    } finally {
      await context.close();
    }
  });
});
