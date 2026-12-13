import { generateKeyPairSync, sign } from 'node:crypto';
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

    const { publicKey, privateKey } = generateKeyPairSync('ed25519');
    const jwk = publicKey.export({ format: 'jwk' }) as { x?: string };
    expect(jwk.x).toBeTruthy();
    const publicKeyBase64Url = jwk.x!;

    // Start a real pending device link code against the running backend so device-approve + poll creates a dedicated test device.
    const startResp = await personaPage.request.post(`${targetBase}/api/v1/devices/link/start`, {
      headers: {
        'Idempotency-Key': `pw-dev-start-${Date.now()}`,
      },
      data: {
        kind: 'desktop',
        name: `pw-device-${Date.now()}`,
        public_key: publicKeyBase64Url,
      },
    });
    expect(startResp.status()).toBeLessThan(300);
    const started = (await startResp.json()) as { user_code?: string; device_code?: string };
    expect(started.user_code).toBeTruthy();
    expect(started.device_code).toBeTruthy();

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

    // Complete the Ed25519 poll handshake so the dedicated test device row is materialized without mutating seeded devices.
    const pollSignature = sign(
      null,
      Buffer.from(`hugo-device-link-v1:${started.device_code!}`, 'utf8'),
      privateKey,
    ).toString('base64');
    const pollResp = await personaPage.request.post(`${targetBase}/api/v1/devices/link/poll`, {
      data: {
        device_code: started.device_code!,
        signature: pollSignature,
      },
    });
    expect(pollResp.status()).toBe(200);
    const polled = (await pollResp.json()) as { status?: string; device_id?: string };
    expect(polled.status).toBe('linked');
    expect(polled.device_id).toBeTruthy();

    await personaPage.reload({ waitUntil: 'domcontentloaded' });
    const createdRow = personaPage.locator(
      `[data-testid="device-row"][data-device-id="${polled.device_id!}"]`,
    );
    await expect(createdRow).toBeVisible();
    await expect(createdRow.getByTestId('device-status-pill')).toContainText('Linked');
    await createdRow.getByTestId('device-revoke').click();
    await expect(createdRow.getByTestId('device-status-pill')).toContainText('Revoked');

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
