import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S15 Companions (/companions) — owner@acme.test', () => {
  test.use({ personaEmail: 'owner@acme.test' });

  test('WEB-COMPANIONS AC5: exercises companion-new, companion-create, companion-sleep, companion-wake, companion-destroy, and companion-limit', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    await personaPage.goto(`${targetBase}/companions`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-companions-owner',
      persona: 'owner@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-companions')).toBeVisible();
    await expect(personaPage.getByTestId('companion-new')).toBeVisible();

    // Open create dialog and inspect provider, size, region controls.
    await personaPage.getByTestId('companion-new').click();
    await expect(personaPage.getByTestId('companion-create-dialog')).toBeVisible();
    await expect(personaPage.getByTestId('companion-provider-select')).toBeVisible();
    await expect(personaPage.getByTestId('companion-size-select')).toBeVisible();
    await expect(personaPage.getByTestId('companion-region-select')).toBeVisible();

    const uniqueName = `pw-companion-${Date.now()}`;
    await personaPage.getByTestId('companion-name-input').fill(uniqueName);
    await personaPage.getByTestId('companion-create').click();

    // Either the new companion card renders or the plan limit banner (`companion-limit`) appears.
    const limitBanner = personaPage.getByTestId('companion-limit');
    const createdCard = personaPage
      .getByTestId('companion-card')
      .filter({ hasText: uniqueName })
      .first();

    await expect(limitBanner.or(createdCard)).toBeVisible();

    if (await createdCard.isVisible()) {
      const sleepBtn = createdCard.getByTestId('companion-sleep');
      const wakeBtn = createdCard.getByTestId('companion-wake');

      if (await sleepBtn.isVisible()) {
        await sleepBtn.click();
        await expect(createdCard.getByTestId('companion-status-pill')).toContainText(/Stopped|Stopping/);
      }
      if (await wakeBtn.isVisible()) {
        await wakeBtn.click();
        await expect(createdCard.getByTestId('companion-status-pill')).toContainText(/Running|Creating/);
      }

      await createdCard.getByTestId('companion-destroy').click();
      await expect(personaPage.getByTestId('companion-destroy-dialog')).toBeVisible();
      await personaPage.getByTestId('companion-destroy-confirm').click();
      await expect(createdCard).toHaveCount(0);
    } else {
      await expect(personaPage.getByTestId('companion-plan-link')).toHaveAttribute(
        'href',
        '/portal/plan',
      );
    }

    expect(pageErrors).toEqual([]);
  });
});

test.describe('S15 Companions (/companions) — viewer@acme.test', () => {
  test.use({ personaEmail: 'viewer@acme.test' });

  test('WEB-COMPANIONS AC4: hides mutating companion controls for viewer', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    await personaPage.goto(`${targetBase}/companions`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-companions-viewer',
      persona: 'viewer@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-companions')).toBeVisible();
    await expect(personaPage.getByTestId('companion-new')).toHaveCount(0);
    await expect(personaPage.getByTestId('companion-destroy')).toHaveCount(0);
    expect(pageErrors).toEqual([]);
  });
});
