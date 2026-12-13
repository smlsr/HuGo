import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S35 Research Gatherer (/research)', () => {
  test('AC-PW-1: owner inspects research bundles, sources, contradictions, and exports', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    annotateCase(testInfo, {
      caseId: 's35-research-owner',
      persona: 'owner@acme.test',
      url: `${targetBaseURL}/research`,
      area: 'web',
    });

    await personaPage.goto(`${targetBaseURL}/research`, { waitUntil: 'domcontentloaded' });
    await expect(personaPage.getByTestId('screen-research')).toBeVisible();
    await expect(personaPage.getByTestId('research-new-btn')).toBeVisible();

    const firstRow = personaPage.locator('[data-testid^="research-bundle-row-"]').first();
    if ((await firstRow.count()) > 0) {
      await firstRow.click();
      await expect(personaPage.getByTestId('research-subquestions-card')).toBeVisible();
      await expect(personaPage.getByTestId('research-contradictions-card')).toBeVisible();
      await expect(personaPage.getByTestId('research-sources-card')).toBeVisible();
      await expect(personaPage.getByTestId('research-export-md')).toBeVisible();
      await expect(personaPage.getByTestId('research-export-html')).toBeVisible();
      await expect(personaPage.getByTestId('research-export-pdf')).toBeVisible();
    }
  });

  test.describe('viewer permissions', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC-PW-2: viewer sees read-only research view without launch or cancel actions', async ({
      personaPage,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 's35-research-viewer',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/research`,
        area: 'web',
      });

      await personaPage.goto(`${targetBaseURL}/research`, { waitUntil: 'domcontentloaded' });
      await expect(personaPage.getByTestId('screen-research')).toBeVisible();
      await expect(personaPage.getByTestId('research-new-btn')).toHaveCount(0);
      await expect(personaPage.getByTestId('research-cancel-btn')).toHaveCount(0);
    });
  });
});
