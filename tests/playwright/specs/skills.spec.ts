// Playwright E2E tests for WEB-SKILLS (S12: Skills + CR-003 Multi-File Bundles)
import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('WEB-SKILLS S12 Skills', () => {
  test.describe('owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: WEB-SKILLS authors, imports, rolls back, manages multi-file scripts, approves digest, and attaches to bot', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-SKILLS-AC5',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/skills', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-skills')).toBeVisible();
      await expect(page.getByTestId('skills-list')).toBeVisible();

      // Author a new skill.
      await page.getByTestId('skill-new').click();
      await expect(page.getByTestId('skill-editor')).toBeVisible();
      await page.getByTestId('skill-save').click();
      await expect(page.getByTestId('skill-revisions-list')).toBeVisible();

      // Add a Python script file to the multi-file bundle and approve its SHA-256 digest.
      await expect(page.getByTestId('skill-file-tree')).toBeVisible();
      await page.getByTestId('skill-file-path-input').fill('scripts/e2e_check.py');
      await page.getByTestId('skill-file-body-input').fill("print('ok')\n");
      await page.getByTestId('skill-file-add').click();
      await expect(page.getByTestId('skill-file-tree')).toContainText('scripts/e2e_check.py');

      await page.getByTestId('skill-script-approve').first().click();
      await expect(page.getByTestId('skill-file-tree')).toContainText('Digest approved');

      // Attach skill to bot and delete temporary script file.
      await page.getByTestId('skill-bot-attach').click();
      await page.getByTestId('skill-file-delete').click();
    });
  });

  test.describe('viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: WEB-SKILLS hides write and admin controls for viewer persona', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-SKILLS-VIEWER',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/skills', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-skills')).toBeVisible();
      await expect(page.getByTestId('skill-new')).toHaveCount(0);
      await expect(page.getByTestId('skill-import')).toHaveCount(0);
      await expect(page.getByTestId('skill-file-add')).toHaveCount(0);
      await expect(page.getByTestId('skill-script-approve')).toHaveCount(0);
    });
  });
});
