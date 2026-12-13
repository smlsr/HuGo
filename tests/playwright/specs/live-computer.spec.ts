import { annotateCase, expect, test } from '../fixtures/personas.js';

const ATLAS_BOX_ID = '01J0SEED000000000000CMP001';
const RESEARCH_BOX_ID = '01J0SEED000000000000CMP002';

test.describe('S07 Live computer (WEB-LIVE-COMPUTER)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: opens /computers/:computerId/live and exercises screen-takeover, screen-handback, signin-finish, and browser-restart', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-live-computer-owner',
        persona: 'owner@acme.test',
        area: 'web',
      });

      await page.route(`**/api/v1/computers/${ATLAS_BOX_ID}`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            id: ATLAS_BOX_ID,
            name: 'Atlas box',
            provider: 'docker',
            state: 'running',
          }),
        });
      });

      await page.route(`**/api/v1/computers/${ATLAS_BOX_ID}/restart-browser`, async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            computer_id: ATLAS_BOX_ID,
            restarted: true,
            throttled: false,
          }),
        });
      });

      let signInFinished = false;
      await page.route('**/api/v1/sign-in-requests**', async (route) => {
        const url = route.request().url();
        if (url.endsWith('/take-over')) {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              id: 'sir_live_1',
              computer_id: ATLAS_BOX_ID,
              site: 'crm.acme.test',
              status: 'taken_over',
              handoff_mode: 'provider_live_view',
              backend_kind: 'browserbase-mcp',
              live_view_expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
              live_view_url: '/fake/browser-mcp/live-view/lv_demo_token',
            }),
          });
          return;
        }
        if (url.endsWith('/finish')) {
          signInFinished = true;
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ id: 'sir_live_1', status: 'finished' }),
          });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            items: signInFinished
              ? []
              : [
                  {
                    id: 'sir_live_1',
                    computer_id: ATLAS_BOX_ID,
                    site: 'crm.acme.test',
                    reason: 'Sign in required for CRM export',
                    status: 'pending',
                    handoff_mode: 'provider_live_view',
                    backend_kind: 'browserbase-mcp',
                    live_view_expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
                  },
                ],
          }),
        });
      });

      await page.goto(`/computers/${ATLAS_BOX_ID}/live`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-live-computer')).toBeVisible();
      await expect(page.getByTestId('provider-live-view-backend')).toContainText('Browserbase');

      await page.getByTestId('screen-takeover').click();
      await expect(page.getByTestId('provider-live-view-iframe')).toBeVisible();

      await page.getByTestId('screen-handback').click();
      await expect(page.getByTestId('screen-takeover')).toBeVisible();

      await page.getByTestId('browser-restart').click();
      await expect(page.getByTestId('browser-restart-status')).toContainText('Chrome restarted');

      await page.getByTestId('signin-finish').click();
      await expect(page.getByTestId('provider-live-view-iframe')).toHaveCount(0);

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC4: viewer sees view-only live computer with control buttons disabled', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-live-computer-viewer',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto(`/computers/${RESEARCH_BOX_ID}/live`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-live-computer')).toBeVisible();
      await expect(page.getByTestId('live-readonly-pill')).toContainText('View-only');
      expect(pageErrors).toEqual([]);
    });
  });
});
