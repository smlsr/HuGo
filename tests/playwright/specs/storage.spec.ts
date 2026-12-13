import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S36 Storage & Local Cache Manager (/storage)', () => {
  test('AC-PW-1: owner manages tier policy, cache quota cap, protected auth profiles, and Clear Cache', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    annotateCase(testInfo, {
      caseId: 's36-storage-owner',
      persona: 'owner@acme.test',
      url: `${targetBaseURL}/storage`,
      area: 'web',
    });

    await personaPage.goto(`${targetBaseURL}/storage`, { waitUntil: 'domcontentloaded' });
    const screenStorage = personaPage.getByTestId('screen-storage');
    await expect(screenStorage).toBeVisible();

    const protectedBanner = personaPage.getByTestId('storage-auth-profiles-protected');
    const emptyState = screenStorage.locator('[data-state="empty"]');
    await expect(protectedBanner.or(emptyState).first()).toBeVisible();
    await expect(personaPage.getByTestId('storage-clear-cache-btn')).toBeVisible();

    if (await protectedBanner.isVisible()) {
      await expect(protectedBanner).toContainText('Protected');
      await expect(personaPage.getByTestId('storage-tier-default-select')).toBeEnabled();
      await expect(personaPage.getByTestId('storage-cache-cap-input')).toBeEnabled();
      await expect(personaPage.getByTestId('storage-cache-save-btn')).toBeVisible();
      await expect(personaPage.getByTestId('storage-category-filter-artifacts')).toBeVisible();
    }
  });

  test.describe('viewer permissions', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC-PW-2: viewer cannot save storage policy or clear local cache', async ({
      personaPage,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 's36-storage-viewer',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/storage`,
        area: 'web',
      });

      await personaPage.goto(`${targetBaseURL}/storage`, { waitUntil: 'domcontentloaded' });
      const screenStorage = personaPage.getByTestId('screen-storage');
      await expect(screenStorage).toBeVisible();

      const protectedBanner = personaPage.getByTestId('storage-auth-profiles-protected');
      const emptyState = screenStorage.locator('[data-state="empty"]');
      await expect(protectedBanner.or(emptyState).first()).toBeVisible();

      await expect(personaPage.getByTestId('storage-cache-save-btn')).toHaveCount(0);
      await expect(personaPage.getByTestId('storage-clear-cache-btn')).toHaveCount(0);
      if (await protectedBanner.isVisible()) {
        await expect(personaPage.getByTestId('storage-tier-default-select')).toBeDisabled();
        await expect(personaPage.getByTestId('storage-cache-cap-input')).toBeDisabled();
      }
    });
  });
});
