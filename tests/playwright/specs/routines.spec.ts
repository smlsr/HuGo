// Playwright E2E tests for WEB-ROUTINES (S11: Routines)
import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('WEB-ROUTINES S11 Routines', () => {
  test.describe('owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: WEB-ROUTINES creates, pauses, runs now, rotates webhook, and previews DAG routine on seeded stack', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-ROUTINES-AC5',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/routines', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-routines')).toBeVisible();
      await expect(page.getByTestId('routines-list')).toBeVisible();

      // Open editor, add trigger, toggle DAG mode, preview waves, and save a routine.
      await page.getByTestId('routine-new').click();
      await expect(page.getByTestId('routine-editor')).toBeVisible();
      await page.getByTestId('trigger-add').click();
      await page.getByTestId('routine-workflow-mode-dag').click();
      await page.getByTestId('routine-step-add').click();
      await page.getByTestId('routine-dag-preview').click();
      await expect(page.getByTestId('routine-dag-waves')).toBeVisible();

      await page.getByTestId('routine-name-input').fill('e2e-morning-dag');
      await page.getByTestId('routine-instruction-input').fill('Run E2E DAG check.');
      await page.getByTestId('routine-save').click();
      await expect(page.getByTestId('routines-list')).toContainText('e2e-morning-dag');
      await expect(page.getByTestId('routine-next-fires').first()).toBeVisible();

      // Pause, run now, and rotate webhook secret (or verify graceful 501 unavailable state).
      await page.getByTestId('routine-pause').click();
      await page.getByTestId('routine-run-now').click();
      await expect(page.getByTestId('routine-runs-list')).toBeVisible();
      const webhookPanel = page.getByTestId('routine-webhook-panel');
      await expect(webhookPanel).toBeVisible();
      await expect(webhookPanel).not.toHaveAttribute('data-webhook-state', 'loading');
      const rotateBtn = page.getByTestId('webhook-rotate');
      if ((await rotateBtn.count()) > 0) {
        await rotateBtn.click();
        await expect(page.getByTestId('webhook-secret-once')).toBeVisible();
      } else {
        await expect(webhookPanel).toContainText('Webhook rotation not available yet');
      }
    });
  });

  test.describe('viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: WEB-ROUTINES hides routine write actions for viewer persona', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-ROUTINES-VIEWER',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/routines', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-routines')).toBeVisible();
      await expect(page.getByTestId('routine-new')).toHaveCount(0);
      await expect(page.getByTestId('routine-pause')).toHaveCount(0);
      await expect(page.getByTestId('routine-run-now')).toHaveCount(0);
      await expect(page.getByTestId('webhook-rotate')).toHaveCount(0);
    });
  });
});
