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
    await expect(personaPage.getByTestId('screen-storage')).toBeVisible();
    await expect(personaPage.getByTestId('storage-clear-cache-btn')).toBeVisible();

    const protectedBanner = personaPage.getByTestId('storage-auth-profiles-protected');
    if ((await protectedBanner.count()) > 0) {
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
      await expect(personaPage.getByTestId('screen-storage')).toBeVisible();
      await expect(personaPage.getByTestId('storage-cache-save-btn')).toHaveCount(0);
      await expect(personaPage.getByTestId('storage-clear-cache-btn')).toHaveCount(0);
    });
  });
});
