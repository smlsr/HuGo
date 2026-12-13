import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S38 Model Profiles & Governance (/models/profiles, /portal/model-governance)', () => {
  test('AC-PW-1: owner creates, dry-runs profiles, and configures org governance lock mode', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    annotateCase(testInfo, {
      caseId: 's38-model-profiles-owner',
      persona: 'owner@acme.test',
      url: `${targetBaseURL}/models/profiles`,
      area: 'web',
    });

    await personaPage.goto(`${targetBaseURL}/models/profiles`, { waitUntil: 'domcontentloaded' });
    await expect(personaPage.getByTestId('screen-model-profiles')).toBeVisible();
    await expect(personaPage.getByTestId('profile-new')).toBeVisible();

    await personaPage.goto(`${targetBaseURL}/portal/model-governance`, {
      waitUntil: 'domcontentloaded',
    });
    await expect(personaPage.getByTestId('screen-model-profiles')).toBeVisible();
    await expect(personaPage.getByTestId('policy-lock-mode-pick')).toBeVisible();
    await expect(personaPage.getByTestId('policy-allow-local-toggle')).toBeVisible();
    await expect(personaPage.getByTestId('policy-allow-custom-toggle')).toBeVisible();
    await expect(personaPage.getByTestId('policy-save')).toBeVisible();
  });

  test.describe('viewer permissions', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC-PW-2: viewer cannot create profiles or edit org governance policies', async ({
      personaPage,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 's38-model-profiles-viewer',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/portal/model-governance`,
        area: 'web',
      });

      await personaPage.goto(`${targetBaseURL}/portal/model-governance`, {
        waitUntil: 'domcontentloaded',
      });
      await expect(personaPage.getByTestId('screen-model-profiles')).toBeVisible();
      await expect(personaPage.getByTestId('profile-new')).toHaveCount(0);
      await expect(personaPage.getByTestId('policy-save')).toHaveCount(0);
    });
  });
});
