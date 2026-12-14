import {
  annotateCase,
  ensurePersonaStorageState,
  expect,
  getPersona,
  installPersonaBearerAuth,
  readStorageStateAccessToken,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL, shouldIgnoreHTTPSErrors } from '../playwright.config.js';

test.describe('WEB-ORG-MEMBERS (S25 /portal/members)', () => {
  test('AC5: owner@acme.test invites a member, updates role, and removes after confirm', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const owner = getPersona('owner@acme.test');
    const signIn = await ensurePersonaStorageState(owner, {
      browser,
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });

    annotateCase(testInfo, {
      caseId: 'WEB-ORG-MEMBERS-owner',
      persona: owner.email,
      url: `${targetBaseURL}/portal/members`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      storageState: signIn.storageStatePath,
    });
    await installPersonaBearerAuth(
      context,
      signIn.accessToken ??
        readStorageStateAccessToken(signIn.storageStatePath, new URL(targetBaseURL).origin),
      targetBaseURL,
    );
    const page = await context.newPage();

    try {
      await page.goto(`${targetBaseURL}/portal/members`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-members')).toBeVisible();
      await expect(page.getByTestId('member-invite')).toBeVisible();

      const uniqueEmail = `e2e-member-${Date.now()}@acme.test`;
      await page.getByTestId('member-invite-email').fill(uniqueEmail);
      await page.getByTestId('member-invite-role').selectOption('member');
      await page.getByTestId('member-invite').click();

      const invitedRow = page.locator('[data-testid="member-row"]', { hasText: uniqueEmail });
      await expect(invitedRow).toBeVisible();

      await invitedRow.getByTestId('member-role-select').selectOption('approver');
      await invitedRow.getByTestId('member-role-save').click();
      await expect(page.getByTestId('member-status-banner')).toContainText(uniqueEmail);

      await invitedRow.getByTestId('member-remove').click();
      await expect(page.getByTestId('member-remove-confirm-dialog')).toBeVisible();
      await page.getByTestId('member-remove-confirm').click();
      await expect(invitedRow).toHaveCount(0);
    } finally {
      await context.close();
    }
  });

  test('viewer@acme.test sees read-only members view without admin actions', async ({
    browser,
    baseURL,
  }, testInfo) => {
    const targetBaseURL = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const viewer = getPersona('viewer@acme.test');
    const signIn = await ensurePersonaStorageState(viewer, {
      browser,
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
    });

    annotateCase(testInfo, {
      caseId: 'WEB-ORG-MEMBERS-viewer-gate',
      persona: viewer.email,
      url: `${targetBaseURL}/portal/members`,
      area: 'web',
    });

    const context = await browser.newContext({
      baseURL: targetBaseURL,
      ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
      storageState: signIn.storageStatePath,
    });
    await installPersonaBearerAuth(
      context,
      signIn.accessToken ??
        readStorageStateAccessToken(signIn.storageStatePath, new URL(targetBaseURL).origin),
      targetBaseURL,
    );
    const page = await context.newPage();

    try {
      await page.goto(`${targetBaseURL}/portal/members`, { waitUntil: 'domcontentloaded' });
      await expect(page.getByTestId('screen-portal-members')).toBeVisible();
      await expect(page.getByTestId('member-invite')).toHaveCount(0);
      await expect(page.getByTestId('member-role-save')).toHaveCount(0);
      await expect(page.getByTestId('member-remove')).toHaveCount(0);
    } finally {
      await context.close();
    }
  });
});
