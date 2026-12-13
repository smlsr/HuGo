import { generateKeyPairSync } from 'node:crypto';
import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

function generateEd25519PublicKeyBase64Url(): string {
  const { publicKey } = generateKeyPairSync('ed25519');
  const jwk = publicKey.export({ format: 'jwk' }) as { x?: string };
  if (!jwk.x) {
    throw new Error('Failed to export Ed25519 JWK x coordinate');
  }
  return jwk.x;
}

test.describe('S30 Device Link (/link) — owner@acme.test', () => {
  test.use({ personaEmail: 'owner@acme.test' });

  test('WEB-DEVICE-LINK AC4: exercises link-code-submit with pre-filled code and displays Device linked message', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    const startResp = await personaPage.request.post(`${targetBase}/api/v1/devices/link/start`, {
      headers: {
        'Idempotency-Key': `pw-link-start-${Date.now()}`,
      },
      data: {
        kind: 'desktop',
        name: `pw-link-dev-${Date.now()}`,
        public_key: generateEd25519PublicKeyBase64Url(),
      },
    });
    expect(startResp.status()).toBeLessThan(300);
    const started = (await startResp.json()) as { user_code?: string };
    expect(started.user_code).toBeTruthy();

    await personaPage.goto(
      `${targetBase}/link?code=${encodeURIComponent(started.user_code!)}`,
      { waitUntil: 'domcontentloaded' },
    );
    annotateCase(testInfo, {
      caseId: 'web-device-link-owner',
      persona: 'owner@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-link')).toBeVisible();
    await expect(personaPage.getByTestId('link-code-input')).toHaveValue(started.user_code!);
    await personaPage.getByTestId('link-code-submit').click();

    await expect(personaPage.getByTestId('link-success')).toContainText('Device linked');
    await expect(personaPage.getByTestId('link-view-devices')).toHaveAttribute('href', '/devices');
    expect(pageErrors).toEqual([]);
  });
});

test.describe('S30 Device Link (/link) — viewer@acme.test', () => {
  test.use({ personaEmail: 'viewer@acme.test' });

  test('WEB-DEVICE-LINK AC3: blocks viewer lacking device:write from link-code-submit', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    await personaPage.goto(`${targetBase}/link`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-device-link-viewer',
      persona: 'viewer@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-link')).toBeVisible();
    await expect(personaPage.getByTestId('shell-forbidden')).toBeVisible();
    await expect(personaPage.getByTestId('link-code-submit')).toHaveCount(0);
    expect(pageErrors).toEqual([]);
  });
});
