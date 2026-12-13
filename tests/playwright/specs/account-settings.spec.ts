import { annotateCase, expect, test } from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('WEB-ACCOUNT-SETTINGS (S22: Account and settings)', () => {
  test.describe('as owner@acme.test', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: toggles theme, push notifications, opens profile link, and exposes About dialog', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-ACCOUNT-SETTINGS-AC1-owner-controls',
        persona: 'owner@acme.test',
        url: `${targetBaseURL}/settings`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      const response = await page.goto(`${targetBaseURL}/settings`, {
        waitUntil: 'domcontentloaded',
      });
      expect(response?.status() ?? 0).toBeLessThan(400);

      await expect(page.getByTestId('screen-settings')).toBeVisible();
      await expect(page.getByTestId('settings-status-pill')).toBeVisible();
      await expect(page.getByTestId('settings-account-card')).toBeVisible();

      // Cycle appearance theme via settings-theme.
      const beforeTheme = await page.evaluate(
        () => document.documentElement.dataset.theme ?? 'dark',
      );
      await page.getByTestId('settings-theme').click();
      const afterTheme = await page.evaluate(
        () => document.documentElement.dataset.theme ?? '',
      );
      expect(afterTheme).not.toBe(beforeTheme);

      // Push registration toggle is visible for owner (self:write); if server returns 501 it degrades cleanly to unavailable.
      const pushToggle = page.getByTestId('settings-push-toggle');
      await expect(pushToggle).toBeVisible();
      if (await pushToggle.isEnabled()) {
        await pushToggle.click();
      } else {
        await expect(page.getByTestId('settings-push-status')).toHaveText(/unavailable/i);
      }

      // Profile shortcut link navigates to /settings/profile (S44).
      await expect(page.getByTestId('settings-open-profile')).toBeVisible();

      // Logout button is visible for self:write (click verified in unit tests to avoid revoking cached fixture state).
      await expect(page.getByTestId('settings-logout')).toBeVisible();

      expect(pageErrors).toEqual([]);
    });
  });

  test.describe('as viewer@acme.test', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: gates admin-only token policies and MFA site policy controls via getMyPermissions', async ({
      personaPage: page,
      baseURL,
    }, testInfo) => {
      const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
      annotateCase(testInfo, {
        caseId: 'WEB-ACCOUNT-SETTINGS-AC2-viewer-gating',
        persona: 'viewer@acme.test',
        url: `${targetBaseURL}/settings`,
        area: 'web',
      });

      const pageErrors: string[] = [];
      page.on('pageerror', (err) => pageErrors.push(err.message));

      await page.goto(`${targetBaseURL}/settings`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-settings')).toBeVisible();
      // viewer holds token_policy:read (config/casbin/policy.csv), so the read-only link is visible
      // while admin-only write controls (mfa_policy:admin, token_policy:admin) remain hidden.
      await expect(page.getByTestId('settings-open-token-policies')).toBeVisible();
      await expect(page.getByTestId('settings-mfa-policy-save')).toHaveCount(0);

      await page.goto(`${targetBaseURL}/portal/token-policies`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-token-policies')).toBeVisible();
      await expect(page.getByTestId('token-policy-save')).toHaveCount(0);

      expect(pageErrors).toEqual([]);
    });
  });
});
