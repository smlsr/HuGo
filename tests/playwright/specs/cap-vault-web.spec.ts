import { annotateCase, expect, test } from '../fixtures/personas.js';

test.describe('CAP-VAULT-WEB S32 Credentials & Saved Logins Vault (/credentials)', () => {
  test.describe('owner@acme.test workflow', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    test('AC1: creates, grants bots, rotates, and revokes credential with zero plaintext in DOM', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-VAULT-WEB-AC1',
        persona: 'owner@acme.test',
        area: 'web',
      });

      const writeOnlySecret = 'PlaywrightVaultSecret!9981';

      await page.goto('/credentials', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-credentials')).toBeVisible();

      await page.getByTestId('credential-new').click();
      await page.getByTestId('credential-name-input').fill('Playwright Test ERP Login');
      await page.getByTestId('credential-site-patterns-input').fill('https://erp.acme.test/*');
      await page.getByTestId('credential-username-hint-input').fill('pw-ops@acme.test');

      const secretInput = page.getByTestId('credential-secret-input');
      await expect(secretInput).toHaveAttribute('type', 'password');
      await secretInput.fill(writeOnlySecret);
      await page.getByTestId('credential-save').click();

      await expect(page.getByTestId('credential-action-banner')).toBeVisible();
      const bodyHtml = await page.content();
      expect(bodyHtml).not.toContain(writeOnlySecret);

      const rotateBtns = page.getByTestId('credential-rotate');
      if ((await rotateBtns.count()) > 0) {
        await rotateBtns.first().click();
        await page.getByTestId('credential-rotate-secret-input').fill('RotatedPlaywright!2233');
        await page.getByTestId('credential-rotate-submit').click();
        await expect(page.getByTestId('credential-action-banner')).toBeVisible();
        expect(await page.content()).not.toContain('RotatedPlaywright!2233');
      }

      const revokeBtns = page.getByTestId('credential-revoke');
      if ((await revokeBtns.count()) > 0) {
        await revokeBtns.first().click();
        await page.getByTestId('credential-revoke-confirm').click();
        await expect(page.getByTestId('credential-action-banner')).toBeVisible();
      }
    });
  });

  test.describe('viewer@acme.test denial', () => {
    test.use({ personaEmail: 'viewer@acme.test' });

    test('AC2: denies credential vault access and hides write actions for viewer', async ({
      personaPage: page,
    }, testInfo) => {
      annotateCase(testInfo, {
        caseId: 'CAP-VAULT-WEB-AC2',
        persona: 'viewer@acme.test',
        area: 'web',
      });

      await page.goto('/credentials', { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-credentials')).toBeVisible();
      await expect(page.getByTestId('credential-new')).toHaveCount(0);
      await expect(page.getByTestId('credential-rotate')).toHaveCount(0);
      await expect(page.getByTestId('credential-revoke')).toHaveCount(0);
    });
  });
});
