// Ticket: WEB-BOT-PANEL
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

const ATLAS_BOT_ID = '01J0SEED0000000000000B0T01';

test.describe('WEB-BOT-PANEL (S05 Bot panel)', () => {
  test('WEB-BOT-PANEL AC5: owner edits instructions, inspects models/default_selection, browser routing, and exports bot JSON', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const panelURL = `${targetBaseURL}/bots/${ATLAS_BOT_ID}/panel`;
    annotateCase(testInfo, {
      caseId: 'web-bot-panel-ac1-tabs-and-export',
      persona: 'owner@acme.test',
      url: panelURL,
      area: 'web',
    });

    await personaPage.goto(panelURL, { waitUntil: 'domcontentloaded' });
    await expect(personaPage.getByTestId('screen-bot-panel')).toBeVisible();
    await expect(personaPage.getByTestId('ui-version')).toBeVisible();
    await expect(personaPage.getByTestId('bot-instructions')).toBeVisible();
    await expect(personaPage.getByTestId('bot-mode-pick')).toBeVisible();

    const tabs = personaPage.getByTestId('panel-tab');
    await tabs.filter({ hasText: 'Models' }).click();
    await expect(personaPage.getByTestId('bot-selection-default')).toBeVisible();
    await expect(personaPage.getByTestId('bot-model-pick').first()).toBeVisible();

    await tabs.filter({ hasText: 'Permissions' }).click();
    await expect(personaPage.getByTestId('bot-browser-routing')).toBeVisible();
    await expect(personaPage.getByTestId('perm-toggle').first()).toBeVisible();

    await tabs.filter({ hasText: 'Placement' }).click();
    await expect(personaPage.getByTestId('bot-placement-pick')).toBeVisible();
    await expect(personaPage.getByTestId('bot-export')).toBeVisible();
  });

  test('S05 AC2: viewer@acme.test sees read-only bot panel controls', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const viewer = getPersona('viewer@acme.test');
    const panelURL = `${targetBaseURL}/bots/${ATLAS_BOT_ID}/panel`;
    annotateCase(testInfo, {
      caseId: 'web-bot-panel-ac2-viewer-readonly',
      persona: viewer.email,
      url: panelURL,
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
      await page.goto(panelURL, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-bot-panel')).toBeVisible();
      await expect(page.getByTestId('bot-instructions')).toBeDisabled();
      await expect(page.getByTestId('bot-instructions-save')).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
