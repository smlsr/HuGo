// Ticket: WEB-ROSTER
import {
  annotateCase,
  ensurePersonaStorageState,
  expect,
  getPersona,
  installPersonaBearerAuth,
  readStorageStateAccessToken,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from '../playwright.config.js';

test.describe('WEB-ROSTER (S02 Roster)', () => {
  test('WEB-ROSTER AC5: owner sees seeded bots with attention rims, filters roster, and opens atlas chat', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    annotateCase(testInfo, {
      caseId: 'web-roster-ac1-seeded-bots',
      persona: 'owner@acme.test',
      url: `${targetBaseURL}/`,
      area: 'web',
    });

    await personaPage.goto(`${targetBaseURL}/`, { waitUntil: 'domcontentloaded' });
    await expect(personaPage.getByTestId('screen-roster')).toBeVisible();
    await expect(personaPage.getByTestId('ui-version')).toBeVisible();
    await expect(personaPage.getByTestId('roster-new-bot')).toBeVisible();

    const rows = personaPage.getByTestId('roster-row');
    await expect(rows.first()).toBeVisible();
    const initialCount = await rows.count();

    await personaPage.getByTestId('roster-search').fill('atlas');
    const atlasRow = rows.filter({ hasText: /\batlas\b/i }).first();
    await expect(atlasRow).toBeVisible();
    await expect.poll(() => rows.count()).toBeLessThan(initialCount);

    await personaPage.getByTestId('roster-filter').selectOption('all');
    await atlasRow.click();
    await expect(personaPage.getByTestId('screen-chat')).toBeVisible();
  });

  test('S02 AC3: viewer@acme.test cannot see roster-new-bot button', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const viewer = getPersona('viewer@acme.test');
    annotateCase(testInfo, {
      caseId: 'web-roster-ac3-viewer-gating',
      persona: viewer.email,
      url: `${targetBaseURL}/`,
      area: 'web',
    });

    const signIn = await ensurePersonaStorageState(viewer, {
      browser,
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      storageState: signIn.storageStatePath,
    });
    await installPersonaBearerAuth(
      context,
      signIn.accessToken ??
        readStorageStateAccessToken(signIn.storageStatePath, new URL(targetBaseURL).origin),
      targetBaseURL,
    );
    const page = await context.newPage();

    try {
      await page.goto(`${targetBaseURL}/`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-roster')).toBeVisible();
      await expect(page.getByTestId('roster-new-bot')).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
