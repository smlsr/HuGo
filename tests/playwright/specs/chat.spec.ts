// Ticket: WEB-CHAT
import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

const ATLAS_BOT_ID = '01J0SEED0000000000000B0T01';
const ATLAS_CONV_ID = '01J0SEED000000000000C0NV01';

test.describe('WEB-CHAT (S03 Chat)', () => {
  test('WEB-CHAT AC5: renders seeded atlas chat, opens inline model selector and research toggle, and posts a turn', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const chatURL = `${targetBaseURL}/bots/${ATLAS_BOT_ID}/c/${ATLAS_CONV_ID}`;
    annotateCase(testInfo, {
      caseId: 'web-chat-ac1-send-and-model-selector',
      persona: 'owner@acme.test',
      url: chatURL,
      area: 'web',
    });

    await personaPage.goto(chatURL, { waitUntil: 'domcontentloaded' });
    await expect(personaPage.getByTestId('screen-chat')).toBeVisible();
    await expect(personaPage.getByTestId('ui-version')).toBeVisible();
    await expect(personaPage.getByTestId('composer-input')).toBeVisible();
    await expect(personaPage.getByTestId('model-selector-pill')).toBeVisible();

    const pill = personaPage.getByTestId('model-selector-pill');
    if (await pill.isEnabled()) {
      await pill.click();
      await expect(personaPage.getByTestId('model-mode-cloud')).toBeVisible();
      await expect(personaPage.getByTestId('model-effort-pick')).toBeVisible();
      await expect(personaPage.getByTestId('model-manage-profiles')).toBeVisible();
      await pill.click();
    }

    const researchToggle = personaPage.getByTestId('composer-mode-research');
    if (await researchToggle.isVisible()) {
      await researchToggle.click();
      await expect(researchToggle).toHaveAttribute('aria-pressed', 'true');
      await researchToggle.click();
    }

    await personaPage.getByTestId('composer-input').fill('Ping from Playwright S03');
    await personaPage.getByTestId('composer-send').click();
    await expect(
      personaPage.getByTestId('message-list').getByText('Ping from Playwright S03').first(),
    ).toBeVisible();

    await personaPage.getByTestId('bot-panel-open').click();
    await expect(personaPage.getByTestId('screen-bot-panel')).toBeVisible();
  });
});
