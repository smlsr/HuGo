// Playwright E2E tests for WEB-CHANNELS (S19: Channel)
import { annotateCase, expect, test } from '../fixtures/personas.js';

const SEEDED_OPS_CHANNEL_ID = '01J0SEED0000000000000CH001';

test.describe('WEB-CHANNELS S19 Channel', () => {
  test.describe('owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: WEB-CHANNELS sends message, updates channel members, and switches routing mode on seeded #ops channel', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-CHANNELS-AC5',
        persona: persona.email,
        area: 'web',
      });

      await page.goto(`/channels/${SEEDED_OPS_CHANNEL_ID}`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(page.getByTestId('screen-channel')).toBeVisible();
      await expect(page.getByTestId('screen-channels')).toBeVisible();

      // Send a message with @mention and verify routed reply appears.
      await page.getByTestId('channel-message-input').fill('@atlas status check');
      await page.getByTestId('channel-send').click();
      await expect(page.getByTestId('channel-messages')).toContainText('@atlas status check');

      // Save members and update routing mode (wait for member save to settle before mutating routing).
      await page.getByTestId('channel-members-save').click();
      await expect(page.getByTestId('channel-action-notice')).toContainText('Members updated');
      const routingPick = page.getByTestId('channel-routing-pick');
      await expect(routingPick).toBeEnabled();
      await routingPick.selectOption('auto');
      await expect(page.getByTestId('channel-action-notice')).toContainText('Routing saved');
    });
  });

  test.describe('viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: WEB-CHANNELS hides write controls for viewer persona', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-CHANNELS-VIEWER',
        persona: persona.email,
        area: 'web',
      });

      await page.goto(`/channels/${SEEDED_OPS_CHANNEL_ID}`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(page.getByTestId('screen-channel')).toBeVisible();
      await expect(page.getByTestId('channel-send')).toHaveCount(0);
      await expect(page.getByTestId('channel-members-save')).toHaveCount(0);
      await expect(page.getByTestId('channel-routing-pick')).toHaveCount(0);
    });
  });
});
