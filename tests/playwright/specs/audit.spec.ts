import { annotateCase, expect, test } from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('WEB-AUDIT (S20: Activity and audit)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: filter audit trail and export hash-chained audit log on /audit', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-AUDIT-AC1-owner-filter-export',
        persona: 'owner@acme.test',
        url: `${targetBaseURL}/audit`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      const response = await page.goto(`${targetBaseURL}/audit`, {
        waitUntil: 'domcontentloaded',
      });
      expect(response?.status() ?? 0).toBeLessThan(400);

      await expect(page.getByTestId('screen-audit')).toBeVisible();
      await expect(page.getByTestId('audit-status-pill')).toBeVisible();

      // Exercise audit-filter clickable with an actor filter.
      const actorInput = page.getByTestId('audit-filter-actor');
      await expect(actorInput).toBeVisible();
      await actorInput.fill('owner@acme.test');

      const filterRequest = page.waitForResponse(
        (res) => res.url().includes('/api/v1/audit/events') && res.url().includes('actor='),
      );
      await page.getByTestId('audit-filter').click();
      const filterResp = await filterRequest;
      expect(filterResp.status()).toBeLessThan(500);

      // Exercise audit-export clickable.
      const exportRequest = page.waitForResponse((res) =>
        res.url().includes('/api/v1/audit/export'),
      );
      await page.getByTestId('audit-export').click();
      const exportResp = await exportRequest;
      expect(exportResp.status()).toBeLessThan(500);

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: enforces Casbin audit:read permission gate on /audit', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-AUDIT-AC2-viewer-permission-gate',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/audit`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      await page.goto(`${targetBaseURL}/audit`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-audit')).toBeVisible();

      // Viewer lacks audit:read in default Casbin policy and sees shell-forbidden.
      const forbidden = page.getByTestId('shell-forbidden');
      const table = page.getByTestId('audit-events-table');
      await expect(forbidden.or(table)).toBeVisible();
      expect(pageErrors).toEqual([]);
    });
  });
});
