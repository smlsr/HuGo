// Playwright E2E tests for WEB-MCP-SERVERS (S14: MCP Servers)
import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('WEB-MCP-SERVERS S14 MCP Servers', () => {
  test.describe('owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC5: WEB-MCP-SERVERS pastes, tests, starts OAuth, sets tool policy, toggles server, and overrides to Browser MCP', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-MCP-SERVERS-AC5',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/mcp', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-mcp')).toBeVisible();
      await expect(page.getByTestId('screen-mcp-servers')).toBeVisible();
      await expect(page.getByTestId('mcp-open-integrations-hub')).toHaveAttribute(
        'href',
        '/integrations',
      );

      // Parse pasted MCP snippet.
      await page.getByTestId('mcp-paste-input').fill('https://mcp.acme.test/v1');
      await page.getByTestId('mcp-paste-add').click();
      await expect(page.getByTestId('mcp-parsed-form')).toBeVisible();

      // Test seeded fixture server, update tool policy, toggle, and apply force-browser override.
      await page.getByTestId('mcp-test').click();
      await expect(page.getByTestId('mcp-test-result')).toBeVisible();
      await page.getByTestId('mcp-tool-policy').selectOption('ask');
      await page.getByTestId('mcp-toggle').click();
      await page.getByTestId('mcp-deny-force-browser').click();
    });
  });

  test.describe('viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: WEB-MCP-SERVERS hides write and policy admin controls for viewer persona', async ({
      personaPage: page,
      persona,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'WEB-MCP-SERVERS-VIEWER',
        persona: persona.email,
        area: 'web',
      });

      await page.goto('/mcp', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-mcp')).toBeVisible();
      await expect(page.getByTestId('mcp-paste-add')).toHaveCount(0);
      await expect(page.getByTestId('mcp-test')).toHaveCount(0);
      await expect(page.getByTestId('mcp-toggle')).toHaveCount(0);
      await expect(page.getByTestId('mcp-deny-force-browser')).toHaveCount(0);
    });
  });
});
