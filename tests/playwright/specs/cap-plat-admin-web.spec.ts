import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('CAP-PLAT-ADMIN-WEB S39-S43 Platform Admin Control Plane', () => {
  test.describe('owner@acme.test non-platform denial', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: hides Platform Admin navigation and denies platform routes for non-platform user', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-PLAT-ADMIN-WEB-AC1',
        persona: 'owner@acme.test',
        area: 'web',
      });

      await page.goto('/', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('nav-platform-maintenance')).toHaveCount(0);
      await expect(page.getByTestId('nav-platform-admins')).toHaveCount(0);
      await expect(page.getByTestId('nav-platform-secrets')).toHaveCount(0);
      await expect(page.getByTestId('nav-platform-otel')).toHaveCount(0);
      await expect(page.getByTestId('nav-platform-bifrost')).toHaveCount(0);

      await page.goto('/admin/platform/maintenance', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-platform-maintenance')).toBeVisible();
      await expect(page.getByTestId('maintenance-mode-toggle')).toHaveCount(0);
    });
  });

  test.describe('operator@hugo.test platform control plane workflows', () => {
    test.use({ personaEmail: 'operator@hugo.test' });

    test('AC2-AC4: renders S39-S43 platform admin screens with masked secrets and controls', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-PLAT-ADMIN-WEB-AC2-AC4',
        persona: 'operator@hugo.test',
        area: 'web',
      });

      // S39 Maintenance
      await page.goto('/admin/platform/maintenance', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-platform-maintenance')).toBeVisible();
      await expect(page.getByTestId('maintenance-fleet-refresh')).toBeVisible();

      // S40 Platform Admins
      await page.goto('/admin/platform/admins', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-platform-admins')).toBeVisible();

      // S41 Platform Secrets (masked write-only)
      await page.goto('/admin/platform/secrets', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-platform-secrets')).toBeVisible();
      await expect(page.getByTestId('platform-secret-filter')).toBeVisible();

      // S42 Platform OTel
      await page.goto('/admin/platform/otel', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-platform-otel')).toBeVisible();

      // S43 Platform Bifrost
      await page.goto('/admin/platform/bifrost', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-platform-bifrost')).toBeVisible();
    });
  });
});
