import { annotateCase, expect, test } from '../fixtures/personas.js';

const ATLAS_BOT_ID = '01J0SEED0000000000000B0T01';
const SCOUT_BOT_ID = '01J0SEED0000000000000B0T02';

test.describe('S10 Approvals inbox (WEB-APPROVALS-INBOX)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: opens /approvals and exercises inbox-filter-bot, inbox-row, and inbox-bulk-allow', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-approvals-inbox-owner',
        persona: 'owner@acme.test',
        area: 'web',
      });

      const answered = new Set<string>();
      await page.route('**/api/v1/bots**', async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            items: [
              { id: ATLAS_BOT_ID, name: 'atlas' },
              { id: SCOUT_BOT_ID, name: 'scout' },
            ],
          }),
        });
      });

      await page.route('**/api/v1/approvals**', async (route) => {
        const url = route.request().url();
        if (route.request().method() === 'POST' && url.endsWith('/answer')) {
          const match = /\/approvals\/([^/]+)\/answer/.exec(url);
          if (match?.[1]) answered.add(match[1]);
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ id: match?.[1] ?? '', status: 'answered', answer: 'allow_once' }),
          });
          return;
        }
        const items = [
          {
            id: '01J0SEED000000000000APR001',
            kind: 'send',
            summary: 'Send Q3 summary email to ops@acme.test',
            status: 'open',
            detail: { bot_id: ATLAS_BOT_ID, tool: 'email__send' },
          },
          {
            id: '01J0SEED000000000000APR010',
            kind: 'send',
            summary: 'Send Q3 summary email to finance@acme.test',
            status: 'open',
            detail: { bot_id: ATLAS_BOT_ID, tool: 'email__send' },
          },
          {
            id: '01J0SEED000000000000APR002',
            kind: 'pay',
            summary: 'Charge $49.00 USD on Acme card',
            status: 'open',
            detail: { bot_id: SCOUT_BOT_ID, tool: 'billing__charge' },
          },
        ].filter((item) => !answered.has(item.id));

        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ items }),
        });
      });

      await page.goto('/approvals', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-approvals')).toBeVisible();
      await expect(page.getByTestId('screen-approvals-inbox')).toBeVisible();

      const rows = page.getByTestId('inbox-row');
      await expect(rows).toHaveCount(3);

      // Filter by bot (`inbox-filter-bot`)
      await page.getByTestId('inbox-filter-bot').selectOption(SCOUT_BOT_ID);
      await expect(rows).toHaveCount(1);

      // Open approval card (`inbox-row`)
      await rows.first().click();
      await expect(page.getByTestId('approval-card')).toBeVisible();

      // Switch back to all bots and bulk allow identical actions (`inbox-bulk-allow`)
      await page.getByTestId('inbox-filter-bot').selectOption('all');
      await expect(rows).toHaveCount(3);
      await page.getByTestId('inbox-bulk-allow').click();
      await expect(page.getByTestId('inbox-bulk-result')).toContainText(
        'Allowed 2 identical actions.',
      );

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC4: viewer sees disabled bulk allow on /approvals', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-approvals-inbox-viewer',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto('/approvals', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-approvals')).toBeVisible();
      await expect(page.getByTestId('inbox-readonly-pill')).toContainText('View-only');
      await expect(page.getByTestId('inbox-bulk-allow')).toBeDisabled();
      expect(pageErrors).toEqual([]);
    });
  });
});
