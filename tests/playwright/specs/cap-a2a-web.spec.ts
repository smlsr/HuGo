import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('CAP-A2A-WEB S31 A2A Delegation Board (/assignments)', () => {
  test.describe('owner@acme.test workflow', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: lists assignments, filters by status, opens detail drawer, and cancels active assignment', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-A2A-WEB-AC1',
        persona: 'owner@acme.test',
        area: 'web',
      });

      await page.goto('/assignments', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-assignments')).toBeVisible();
      await expect(page.getByTestId('assignment-filter-status')).toBeVisible();

      const rows = page.getByTestId('assignment-row');
      if ((await rows.count()) > 0) {
        await rows.first().click();
        await expect(page.getByTestId('assignment-detail-drawer')).toBeVisible();
        await expect(page.getByTestId('assignment-delegation-tree')).toBeVisible();
        await expect(page.getByTestId('assignment-payload')).toBeVisible();
        await expect(page.getByTestId('assignment-audit-trail')).toBeVisible();
      }

      await page.getByTestId('assignment-filter-status').selectOption('working');
      await expect(page.getByTestId('assignment-filter-status')).toHaveValue('working');

      const cancelButtons = page.getByTestId('assignment-cancel');
      if ((await cancelButtons.count()) > 0) {
        await cancelButtons.first().click();
        await page.getByTestId('assignment-cancel-confirm').click();
        await expect(page.getByTestId('assignment-action-banner')).toBeVisible();
      }
    });
  });

  test.describe('viewer@acme.test permission gating', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: hides assignment-cancel without assignment:write capability', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-A2A-WEB-AC2',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto('/assignments', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-assignments')).toBeVisible();
      await expect(page.getByTestId('assignment-cancel')).toHaveCount(0);
    });
  });
});
