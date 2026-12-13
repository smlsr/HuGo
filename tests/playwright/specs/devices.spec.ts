import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S16 Devices (/devices) — owner@acme.test', () => {
  test.use({ personaEmail: 'owner@acme.test' });

  test('WEB-DEVICES AC5: exercises device-approve and device-revoke', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    // Start a real pending device link code against the running backend so device-approve succeeds end-to-end.
    const startResp = await personaPage.request.post(`${targetBase}/api/v1/devices/link/start`, {
      headers: {
        'Idempotency-Key': `pw-dev-start-${Date.now()}`,
      },
      data: {
        kind: 'desktop',
        name: `pw-device-${Date.now()}`,
      },
    });
    expect(startResp.status()).toBeLessThan(300);
    const started = (await startResp.json()) as { user_code?: string };
    expect(started.user_code).toBeTruthy();

    await personaPage.goto(`${targetBase}/devices`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-devices-owner',
      persona: 'owner@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-devices')).toBeVisible();
    const deviceLabel = `pw-linked-${Date.now()}`;
    await personaPage.getByTestId('device-approve-code').fill(started.user_code!);
    await personaPage.getByTestId('device-approve-name').fill(deviceLabel);
    await personaPage.getByTestId('device-approve').click();

    await expect(personaPage.getByTestId('device-approved-notice')).toContainText('Device linked');

    const revokeButtons = personaPage.getByTestId('device-revoke');
    if ((await revokeButtons.count()) > 0) {
      const targetRow = personaPage.getByTestId('device-row').filter({ has: revokeButtons.first() }).first();
      await targetRow.getByTestId('device-revoke').click();
      await expect(targetRow.getByTestId('device-status-pill')).toContainText('Revoked');
    }

    expect(pageErrors).toEqual([]);
  });
});

test.describe('S16 Devices (/devices) — viewer@acme.test', () => {
  test.use({ personaEmail: 'viewer@acme.test' });

  test('WEB-DEVICES AC4: hides device-approve and device-revoke for viewer', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    await personaPage.goto(`${targetBase}/devices`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-devices-viewer',
      persona: 'viewer@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-devices')).toBeVisible();
    await expect(personaPage.getByTestId('device-approve')).toHaveCount(0);
    await expect(personaPage.getByTestId('device-revoke')).toHaveCount(0);
    expect(pageErrors).toEqual([]);
  });
});
