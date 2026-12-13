import { annotateCase, expect, test } from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('WEB-HEALTH (S21: System Health & Build Versions)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: displays live fleet health, refreshes probes, and renders version footer + About dialog', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-HEALTH-AC1-owner-fleet-health',
        persona: 'owner@acme.test',
        url: `${targetBaseURL}/health`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      const response = await page.goto(`${targetBaseURL}/health`, {
        waitUntil: 'domcontentloaded',
      });
      expect(response?.status() ?? 0).toBeLessThan(400);

      await expect(page.getByTestId('system-health-page')).toBeVisible();
      await expect(page.getByTestId('system-health-status-pill')).toBeVisible();
      await expect(page.getByTestId('system-health-cards')).toBeVisible();
      await expect(page.getByTestId('health-card-ui')).toBeVisible();
      await expect(page.getByTestId('health-card-fleet')).toBeVisible();

      // Persistent version footer clickables from VERSIONING.md §V8.8 & CAP-UI-VERSION-FOOTER.
      await expect(page.getByTestId('app-version-footer')).toBeVisible();
      await expect(page.getByTestId('ui-version')).toBeVisible();

      // Trigger manual refresh via system-health-refresh.
      const refreshWait = page.waitForResponse((res) =>
        res.url().includes('/api/v1/healthz'),
      );
      await page.getByTestId('system-health-refresh').click();
      const refreshResp = await refreshWait;
      expect(refreshResp.status()).toBe(200);
      expect(refreshResp.headers()['x-hugo-version']).toBeTruthy();

      // Open About HuGo dialog via about-dialog-open.
      await page.getByTestId('about-dialog-open').click();
      await expect(page.getByTestId('about-dialog')).toBeVisible();
      await expect(page.getByTestId('about-version-copy')).toBeVisible();
      await expect(page.getByTestId('about-open-health')).toBeVisible();

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: hides operator controls on /health and gates /admin/system/health', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-HEALTH-AC2-viewer-gating',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/health`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      await page.goto(`${targetBaseURL}/health`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('system-health-page')).toBeVisible();
      await expect(page.getByTestId('health-open-operator')).toHaveCount(0);

      await page.goto(`${targetBaseURL}/admin/system/health`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(page.getByTestId('system-health-page')).toBeVisible();
      await expect(page.getByTestId('shell-forbidden')).toBeVisible();

      expect(pageErrors).toEqual([]);
    });
  });
});
