import { annotateCase, expect, test } from '../fixtures/personas.js';

const ATLAS_BOT_ID = '01J0SEED0000000000000B0T01';
const SESSION_ID = '01J0TEACH00000000000000001';
const SKILL_ID = '01J0SKILL00000000000000099';

test.describe('S09 Teach a task (WEB-TEACH)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: opens /bots/:botId/teach and exercises teach-start, teach-protected-input, teach-stop, draft-save, and draft-test', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-teach-owner',
        persona: 'owner@acme.test',
        area: 'web',
      });

      await page.route(`**/api/v1/bots/${ATLAS_BOT_ID}`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ id: ATLAS_BOT_ID, name: 'atlas' }),
        });
      });

      await page.route(`**/api/v1/bots/${ATLAS_BOT_ID}/teach/sessions`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            id: SESSION_ID,
            bot_id: ATLAS_BOT_ID,
            goal: 'Export weekly leads CSV',
            status: 'recording',
            max_duration_seconds: 600,
          }),
        });
      });

      await page.route(`**/api/v1/teach/sessions/${SESSION_ID}/stop`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            id: SESSION_ID,
            bot_id: ATLAS_BOT_ID,
            goal: 'Export weekly leads CSV',
            status: 'drafted',
            draft: {
              name: 'export-weekly-leads',
              description: 'Exports weekly leads CSV from CRM',
              steps_count: 3,
              skill_md: '---\nname: export-weekly-leads\n---\n# When to use\nWeekly CRM export.',
              replay_yaml: 'steps:\n  - do: click\n    find: [{ role: button, name: Export }]',
            },
          }),
        });
      });

      await page.route(`**/api/v1/teach/sessions/${SESSION_ID}/save`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            id: SESSION_ID,
            bot_id: ATLAS_BOT_ID,
            status: 'saved',
            skill_id: SKILL_ID,
          }),
        });
      });

      await page.route(`**/api/v1/skills/${SKILL_ID}/test`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            id: SKILL_ID,
            ok: true,
            valid: true,
            mode: 'validate',
            output: 'All 7 SKILL.md sections and replay.yaml verified.',
          }),
        });
      });

      await page.goto(`/bots/${ATLAS_BOT_ID}/teach`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-teach')).toBeVisible();

      // 1. Start recording (`teach-start`)
      await page.getByTestId('teach-start').click();
      await expect(page.getByTestId('teach-recording-chrome')).toBeVisible();
      await expect(page.getByTestId('teach-timer')).toBeVisible();

      // 2. Toggle protected input (`teach-protected-input`)
      await page.getByTestId('teach-protected-input').click();
      await expect(page.getByTestId('teach-protected-status')).toContainText(
        'Protected input active',
      );

      // 3. Stop recording (`teach-stop`)
      await page.getByTestId('teach-stop').click();
      await expect(page.getByTestId('draft-skill-card')).toBeVisible();

      // 4. Save draft (`draft-save`)
      await page.getByTestId('draft-save').click();
      await expect(page.getByTestId('draft-save-status')).toContainText('saved');

      // 5. Test skill (`draft-test`)
      await page.getByTestId('draft-test').click();
      await expect(page.getByTestId('draft-test-status')).toContainText('Test run started');

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC4: viewer sees disabled teach controls', async ({ personaPage: page }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-teach-viewer',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto(`/bots/${ATLAS_BOT_ID}/teach`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-teach')).toBeVisible();
      await expect(page.getByTestId('teach-readonly-pill')).toContainText('View-only');
      expect(pageErrors).toEqual([]);
    });
  });
});
