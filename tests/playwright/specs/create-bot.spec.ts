// Ticket: WEB-CREATE-BOT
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

test.describe('WEB-CREATE-BOT (S06 Create a bot)', () => {
  test('WEB-CREATE-BOT AC5: owner describes a job, applies a template, and sees create-bot form ready', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const createURL = `${targetBaseURL}/bots/new`;
    annotateCase(testInfo, {
      caseId: 'web-create-bot-ac1-describe-and-template',
      persona: 'owner@acme.test',
      url: createURL,
      area: 'web',
    });

    await personaPage.goto(createURL, { waitUntil: 'domcontentloaded' });
    await expect(personaPage.getByTestId('screen-create-bot')).toBeVisible();
    await expect(personaPage.getByTestId('ui-version')).toBeVisible();

    await personaPage
      .getByTestId('newbot-describe-input')
      .fill('Compile weekly operations metrics and ask before posting summaries.');
    await personaPage.getByTestId('newbot-describe-send').click();
    await expect(personaPage.getByTestId('newbot-proposal-questions')).toBeVisible();

    await personaPage.getByTestId('newbot-template').first().click();
    await expect(personaPage.getByTestId('bot-name')).not.toHaveValue('');
    await expect(personaPage.getByTestId('newbot-accept')).toBeEnabled();
    await expect(personaPage.getByTestId('newbot-import')).toBeEnabled();
  });

  test('S06 AC2: owner@globex.test on free 1-bot plan sees plan-limit-banner on 403 bot_limit without leaving /bots/new', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const globexOwner = getPersona('owner@globex.test');
    const createURL = `${targetBaseURL}/bots/new`;
    annotateCase(testInfo, {
      caseId: 'web-create-bot-ac2-globex-plan-limit',
      persona: globexOwner.email,
      url: createURL,
      area: 'web',
    });

    const signIn = await ensurePersonaStorageState(globexOwner, {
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
      await page.goto(createURL, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-create-bot')).toBeVisible();
      await page.getByTestId('bot-name').fill('globex-second-bot');
      await page.getByTestId('newbot-accept').click();
      await expect(page.getByTestId('plan-limit-banner')).toBeVisible();
      expect(page.url()).toContain('/bots/new');
    } finally {
      await context.close();
    }
  });
});
