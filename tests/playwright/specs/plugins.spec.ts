// Playwright E2E tests for WEB-PLUGINS (S13: Plugins and Registry)
import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('WEB-PLUGINS S13 Plugins and Registry', () => {
  test.describe('owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: WEB-PLUGINS searches registry, consents install, inspects permission diff, and removes plugin', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-PLUGINS-AC5',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/plugins', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-plugins')).toBeVisible();

      // Search verified registry for seeded acme-crm plugin.
      await page.getByTestId('registry-search-input').fill('acme-crm');
      await page.getByTestId('registry-search').click();
      await expect(page.getByTestId('plugins-registry-list')).toContainText('acme/acme-crm');

      // Open consent card and install if not already installed.
      const installBtn = page.getByTestId('plugin-install').first();
      if (await installBtn.isEnabled()) {
        await installBtn.click();
        await expect(page.getByTestId('install-card')).toBeVisible();
        await page.getByTestId('install-consent').click();
      }
      await expect(page.getByTestId('plugins-installed-list')).toContainText('acme-crm');

      // Open permission diff for update and then remove cleanly.
      await page.getByTestId('plugin-update').first().click();
      await expect(page.getByTestId('plugin-permission-diff')).toBeVisible();
      await page.getByTestId('plugin-remove').first().click();
    });
  });

  test.describe('viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: WEB-PLUGINS hides plugin:admin controls for viewer persona', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-PLUGINS-VIEWER',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/plugins', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-plugins')).toBeVisible();
      await expect(page.getByTestId('registry-search')).toBeVisible();
      await expect(page.getByTestId('plugin-install')).toHaveCount(0);
      await expect(page.getByTestId('plugin-update')).toHaveCount(0);
      await expect(page.getByTestId('plugin-remove')).toHaveCount(0);
    });
  });
});
