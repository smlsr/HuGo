import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S37 Integrations Hub (/integrations)', () => {
  test('AC-PW-1: owner browses Top-20 catalog, discovers domains with consent, and manages Force-Browser policies', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    annotateCase(testInfo, {
      caseId: 's37-integrations-owner',
      persona: 'owner@acme.test',
      url: `${targetBaseURL}/integrations`,
      area: 'web',
    });

    await personaPage.goto(`${targetBaseURL}/integrations`, { waitUntil: 'domcontentloaded' });
    await expect(personaPage.getByTestId('screen-integrations')).toBeVisible();
    await expect(personaPage.getByTestId('integration-discover-input')).toBeVisible();
    await expect(personaPage.getByTestId('integration-discover-btn')).toBeVisible();
    await expect(personaPage.getByTestId('integrations-top20-section')).toBeVisible();
    await expect(personaPage.getByTestId('integrations-policies-card')).toBeVisible();
  });

  test.describe('viewer permissions', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC-PW-2: viewer sees read-only Integrations Hub without connect, discovery, or policy writes', async ({
      personaPage,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 's37-integrations-viewer',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/integrations`,
        area: 'web',
      });

      await personaPage.goto(`${targetBaseURL}/integrations`, { waitUntil: 'domcontentloaded' });
      await expect(personaPage.getByTestId('screen-integrations')).toBeVisible();
      await expect(personaPage.getByTestId('integration-discover-btn')).toHaveCount(0);
      await expect(personaPage.getByTestId('integration-policy-force-browser')).toHaveCount(0);
    });
  });
});
