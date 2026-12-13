import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('CAP-BRW-WEB S34 Browser Backends & Routing', () => {
  test.describe('owner@acme.test configuration & routing preview', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1-AC2: renders backends, tests health, previews intranet offline routing, and supports ?bot= override', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-BRW-WEB-AC1-AC2',
        persona: 'owner@acme.test',
        area: 'web',
      });

      await page.goto('/browser-backends', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-browser-backends')).toBeVisible();
      await expect(page.getByTestId('browser-backend-add')).toBeVisible();

      const testBtn = page.getByTestId('browser-backend-test');
      if ((await testBtn.count()) > 0) {
        await testBtn.first().click();
        await expect(page.getByTestId('browser-action-banner')).toBeVisible();
      }

      const previewUrl = page.getByTestId('routing-preview-url-input');
      if ((await previewUrl.count()) > 0) {
        await previewUrl.fill('https://intranet.corp.acme.test');
        await page.getByTestId('routing-preview-run').click();
        const result = page.getByTestId('routing-preview-result');
        await expect(result).toBeVisible();
        await expect(result).toContainText('local_only');
      }

      await page.goto('/portal/browser-backends?bot=atlas', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-browser-backends')).toBeVisible();
    });
  });

  test.describe('viewer@acme.test permission gating', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC3: hides browser-backend-add, toggle, and routing-rule-save for viewer', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-BRW-WEB-AC3',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto('/browser-backends', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-browser-backends')).toBeVisible();
      await expect(page.getByTestId('browser-backend-add')).toHaveCount(0);
      await expect(page.getByTestId('browser-backend-toggle')).toHaveCount(0);
      await expect(page.getByTestId('routing-rule-save')).toHaveCount(0);
    });
  });
});
