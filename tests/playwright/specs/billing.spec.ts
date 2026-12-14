import { annotateCase, expect, test } from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('WEB-BILLING (S23: Billing and usage + CR-012)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: displays HuGo Cloud vs BYOK/Local usage, filters range/scope/group, exports usage, and manages budget/invoices', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-BILLING-AC1-owner-usage-budget-invoices',
        persona: 'owner@acme.test',
        url: `${targetBaseURL}/portal/billing`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      const response = await page.goto(`${targetBaseURL}/portal/billing`, {
        waitUntil: 'domcontentloaded',
      });
      expect(response?.status() ?? 0).toBeLessThan(400);

      await expect(page.getByTestId('screen-portal-billing')).toBeVisible();
      await expect(page.getByTestId('billing-status-pill')).toBeVisible();
      await expect(page.getByTestId('billing-card-balance')).toBeVisible();
      await expect(page.getByTestId('billing-card-cloud-billed')).toBeVisible();
      await expect(page.getByTestId('billing-card-byok-local')).toBeVisible();

      // Switch billing usage range and scope filters (CR-012).
      await page.getByTestId('usage-range').selectOption('7d');
      await page.getByTestId('billing-scope-filter').selectOption('hugo_cloud');
      await page.getByTestId('billing-scope-filter').selectOption('byok_local');
      await page.getByTestId('billing-scope-filter').selectOption('all');
      await page.getByTestId('usage-group-by').selectOption('call_kind');

      // Export usage report via usage-export.
      const exportWait = page.waitForResponse((res) =>
        res.url().includes('/api/v1/billing/usage/export'),
      );
      await page.getByTestId('usage-export').click();
      const exportResp = await exportWait;
      expect(exportResp.status()).toBeLessThan(500);

      // Admin controls visible for owner@acme.test (billing:admin).
      await expect(page.getByTestId('billing-buy')).toBeVisible();
      await expect(page.getByTestId('budget-save')).toBeVisible();

      // Open invoice modal if at least one invoice row is present.
      const firstInvoiceBtn = page.getByTestId('invoice-open');
      if ((await firstInvoiceBtn.count()) > 0) {
        await firstInvoiceBtn.click();
        await expect(page.getByTestId('billing-invoice-dialog')).toBeVisible();
      }

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: hides billing-buy and budget-save when billing:admin is absent', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-BILLING-AC2-viewer-permission-gate',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/portal/billing`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      await page.goto(`${targetBaseURL}/portal/billing`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(page.getByTestId('screen-portal-billing')).toBeVisible();
      await expect(page.getByTestId('billing-buy')).toHaveCount(0);
      await expect(page.getByTestId('budget-save')).toHaveCount(0);

      expect(pageErrors).toEqual([]);
    });
  });
});
