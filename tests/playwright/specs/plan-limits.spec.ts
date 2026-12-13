import { annotateCase, expect, test } from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('WEB-PLAN-LIMITS (S24: Plan and limits)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: displays resolved entitlements, quota meters, and triggers plan-upgrade', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-PLAN-LIMITS-AC1-owner-entitlements-upgrade',
        persona: 'owner@acme.test',
        url: `${targetBaseURL}/portal/plan`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      const response = await page.goto(`${targetBaseURL}/portal/plan`, {
        waitUntil: 'domcontentloaded',
      });
      expect(response?.status() ?? 0).toBeLessThan(400);

      await expect(page.getByTestId('screen-portal-plan')).toBeVisible();
      await expect(page.getByTestId('plan-status-pill')).toBeVisible();
      await expect(page.getByTestId('plan-limits-grid')).toBeVisible();
      await expect(page.getByTestId('quota-bots')).toBeVisible();
      await expect(page.getByTestId('quota-companions')).toBeVisible();

      const upgradeBtn = page.getByTestId('plan-upgrade');
      await expect(upgradeBtn).toBeVisible();
      await expect(upgradeBtn).toBeEnabled();

      // Seeded acme account is on the 'pro' plan; clicking plan-upgrade creates a checkout session.
      const checkoutWait = page.waitForResponse(
        (res) =>
          res.url().includes('/api/v1/billing/checkout') && res.request().method() === 'POST',
      );
      await upgradeBtn.click();
      const checkoutResp = await checkoutWait;
      expect(checkoutResp.status()).toBeLessThan(500);
      await expect(page.getByTestId('plan-checkout-banner')).toBeVisible();
      await expect(page.getByTestId('plan-checkout-link')).toBeVisible();

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: hides plan-upgrade when billing:admin permission is absent', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-PLAN-LIMITS-AC2-viewer-hides-upgrade',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/portal/plan`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      await page.goto(`${targetBaseURL}/portal/plan`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(page.getByTestId('screen-portal-plan')).toBeVisible();
      await expect(page.getByTestId('plan-upgrade')).toHaveCount(0);

      expect(pageErrors).toEqual([]);
    });
  });
});
