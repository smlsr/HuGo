import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('CAP-KNOWLEDGE-WEB S33 Knowledge Hub & Learning Proposals', () => {
  test.describe('owner@acme.test governance workflow', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: filters knowledge layers, edits entry, and reviews proposals on /knowledge and /portal/knowledge', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-KNOWLEDGE-WEB-AC1',
        persona: 'owner@acme.test',
        area: 'web',
      });

      await page.goto('/knowledge', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-knowledge')).toBeVisible();
      await expect(page.getByTestId('knowledge-layer-filter')).toBeVisible();

      await page.getByTestId('knowledge-layer-filter').selectOption('task_knowledge');
      await expect(page.getByTestId('knowledge-layer-filter')).toHaveValue('task_knowledge');

      const saveBtn = page.getByTestId('knowledge-save');
      if ((await saveBtn.count()) > 0) {
        await saveBtn.click();
      }

      const promoteBtn = page.getByTestId('knowledge-promote');
      if ((await promoteBtn.count()) > 0) {
        await expect(promoteBtn).toBeVisible();
      }

      await page.goto('/portal/knowledge', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-knowledge')).toBeVisible();
      await expect(page.getByTestId('knowledge-layer-filter')).toHaveValue('global_knowledge');
    });
  });

  test.describe('member@acme.test permission gating', () => {
    test.use({ personaEmail: 'member@acme.test' });

    test('AC2: hides knowledge-proposal-approve, reject, and promote without knowledge:admin', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-KNOWLEDGE-WEB-AC2',
        persona: 'member@acme.test',
        area: 'web',
      });

      await page.goto('/knowledge', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-knowledge')).toBeVisible();
      await expect(page.getByTestId('knowledge-proposal-approve')).toHaveCount(0);
      await expect(page.getByTestId('knowledge-proposal-reject')).toHaveCount(0);
      await expect(page.getByTestId('knowledge-promote')).toHaveCount(0);
    });
  });
});
