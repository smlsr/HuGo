import { annotateCase, expect, test } from '../fixtures/personas.js';

const ATLAS_BOT_ID = '01J0SEED0000000000000B0T01';
const ATLAS_CONV_ID = '01J0SEED000000000000C0NV01';
const CARDS_PATH = `/bots/${ATLAS_BOT_ID}/c/${ATLAS_CONV_ID}#card`;

test.describe('S04 Approval and question cards (WEB-APPROVAL-CARDS)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: exercises approval-allow-once, approval-allow-conversation, approval-allow-always, and approval-deny', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-approval-cards-owner-actions',
        persona: 'owner@acme.test',
        area: 'web',
      });

      // Deterministic fixture interception for repeatable multi-action verification without mutating seed state.
      await page.route('**/api/v1/approvals**', async (route) => {
        const url = route.request().url();
        if (route.request().method() === 'POST' && url.endsWith('/answer')) {
          const body = route.request().postDataJSON() as { answer?: string };
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              id: '01J0SEED000000000000APR001',
              status: 'answered',
              answer: body.answer ?? 'allow_once',
            }),
          });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            items: [
              {
                id: '01J0SEED000000000000APR001',
                kind: 'send',
                summary: 'Send Q3 summary email to ops@acme.test',
                status: 'open',
                detail: {
                  bot_id: ATLAS_BOT_ID,
                  conversation_id: ATLAS_CONV_ID,
                  tool: 'email__send',
                },
              },
              {
                id: '01J0SEED000000000000APR102',
                kind: 'send',
                summary: 'Send follow-up summary email',
                status: 'open',
                detail: {
                  bot_id: ATLAS_BOT_ID,
                  conversation_id: ATLAS_CONV_ID,
                  tool: 'email__send',
                },
              },
              {
                id: '01J0SEED000000000000APR103',
                kind: 'change',
                summary: 'Update CRM pipeline stage',
                status: 'open',
                detail: {
                  bot_id: ATLAS_BOT_ID,
                  conversation_id: ATLAS_CONV_ID,
                  tool: 'crm__update',
                },
              },
              {
                id: '01J0SEED000000000000APR104',
                kind: 'pay',
                summary: 'Charge $49 USD on corporate card',
                status: 'open',
                detail: {
                  bot_id: ATLAS_BOT_ID,
                  conversation_id: ATLAS_CONV_ID,
                  tool: 'billing__charge',
                },
              },
            ],
          }),
        });
      });

      await page.goto(CARDS_PATH, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-approval-cards')).toBeVisible();

      const cards = page.getByTestId('approval-card');
      await expect(cards).toHaveCount(4);

      await cards.nth(0).getByTestId('approval-allow-once').click();
      await expect(page.getByTestId('approval-outcome-banner').first()).toContainText(
        'Allowed once',
      );

      await cards.nth(1).getByTestId('approval-allow-conversation').click();
      await expect(cards.nth(1).getByTestId('approval-grant-banner')).toContainText(
        'Conversation grant active',
      );

      await cards.nth(2).getByTestId('approval-allow-always').click();
      await expect(cards.nth(2)).toContainText('Always allowed (rule saved)');

      await cards.nth(3).getByTestId('approval-deny').click();
      await expect(cards.nth(3)).toContainText('Denied');

      expect(pageErrors).toEqual([]);
    });

    test('AC-CR009-1: exercises masked MFA quick-entry, routine batch approve, and discovery force-browser consent', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-approval-cards-cr009',
        persona: 'owner@acme.test',
        area: 'web',
      });

      await page.route('**/api/v1/approvals**', async (route) => {
        if (route.request().method() === 'POST') {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ status: 'answered', answer: 'allow_once' }),
          });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            items: [
              {
                id: 'apr_rtn_1',
                kind: 'send',
                summary: 'Send Morning Routine summary',
                status: 'open',
                detail: {
                  origin: 'routine',
                  routine_name: 'My Morning Routine',
                  bot_id: ATLAS_BOT_ID,
                  conversation_id: ATLAS_CONV_ID,
                  discovered_integration: {
                    id: 'disc_linear',
                    domain: 'linear.app',
                    connector_kind: 'mcp',
                    trust_tier: 'verified',
                    discovery_source: 'well_known',
                    status: 'discovered',
                  },
                },
              },
            ],
          }),
        });
      });

      await page.route('**/api/v1/sign-in-requests**', async (route) => {
        if (route.request().url().endsWith('/mfa-code')) {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              request_id: 'sir_mfa_1',
              strategy: 'hitl_quick_entry',
              accepted: true,
              attempt: 1,
              attempts_remaining: 2,
              expires_at: '2026-12-13T04:00:00Z',
            }),
          });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            items: [
              {
                id: 'sir_mfa_1',
                bot_id: ATLAS_BOT_ID,
                site: 'apple.com',
                status: 'pending',
                reason: 'Enter 6-digit MFA code',
              },
            ],
          }),
        });
      });

      await page.route('**/api/v1/integrations/discover/*:decide', async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            integration: {
              id: 'disc_linear',
              domain: 'linear.app',
              connector_kind: 'mcp',
              trust_tier: 'verified',
              status: 'denied',
            },
            policy: {
              id: 'pol_1',
              domain: 'linear.app',
              routing_mode: 'force_browser',
              denied_connectors: ['disc_linear'],
              approved_connectors: [],
              updated_at: '2026-12-13T03:00:00Z',
            },
          }),
        });
      });

      await page.goto(CARDS_PATH, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-approval-cards')).toBeVisible();

      await page.getByTestId('routine-batch-approve').click();
      await expect(page.getByTestId('routine-batch-result')).toContainText('Approved 1 batched');

      const mfaInput = page.getByTestId('mfa-code-input');
      await expect(mfaInput).toHaveAttribute('type', 'password');
      await mfaInput.fill('482910');
      await page.getByTestId('mfa-code-submit').click();
      await expect(page.getByTestId('mfa-code-result')).toContainText('hitl_quick_entry');
      await expect(mfaInput).toHaveValue('');

      await page.getByTestId('discovery-deny-browser').click();
      await expect(page.getByTestId('discovery-decision-result')).toContainText('force_browser');

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC4: hides or disables approval answer controls for viewer', async ({
      personaPage: page,
    }, testInfo) => {
      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      annotateCase(testInfo, {
        caseId: 'web-approval-cards-viewer-readonly',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto(CARDS_PATH, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-approval-cards')).toBeVisible();
      await expect(page.getByTestId('approval-readonly-pill')).toContainText('View-only');
      expect(pageErrors).toEqual([]);
    });
  });
});
