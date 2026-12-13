import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S17 Models and inference (/models) — owner@acme.test', () => {
  test.use({ personaEmail: 'owner@acme.test' });

  test('WEB-MODELS AC5: exercises engine-add-key, engine-google-mode-pick, xAI filter, models-profiles-tab, apikey-create, and apikey-revoke', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    await personaPage.goto(`${targetBase}/models`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-models-owner',
      persona: 'owner@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-models')).toBeVisible();
    await expect(personaPage.getByTestId('models-policy-banner')).toBeVisible();
    await expect(personaPage.getByTestId('models-profiles-tab')).toHaveAttribute(
      'href',
      '/models/profiles',
    );

    // Connect xAI engine key via engine-add-key and verify Connected status without echoing secret.
    await personaPage.getByTestId('engine-add-key').click();
    await expect(personaPage.getByTestId('engine-add-key-dialog')).toBeVisible();
    await personaPage.getByTestId('engine-provider-select').selectOption('xai');
    const dummySecret = `xai-pw-fake-${Date.now()}`;
    await personaPage.getByTestId('engine-key-input').fill(dummySecret);
    await personaPage.getByTestId('engine-save-key').click();
    await expect(personaPage.getByTestId('engine-status-xai')).toContainText('Connected');

    // Switch Google Gemini backend mode (`engine-google-mode-pick`).
    await personaPage.getByTestId('engine-google-mode-pick').selectOption('google_ai_studio');
    await expect(personaPage.getByTestId('engine-google-mode-status')).toContainText(
      'google_ai_studio',
    );

    // Filter xAI Grok catalog rows.
    await personaPage.getByTestId('models-filter-xai').click();
    await personaPage.getByTestId('models-filter-all').click();

    // Create API key (shown once) and revoke it.
    const keyLabel = `pw-key-${Date.now()}`;
    await personaPage.getByTestId('apikey-name-input').fill(keyLabel);
    await personaPage.getByTestId('apikey-create').click();
    await expect(personaPage.getByTestId('apikey-secret-once')).toBeVisible();

    const createdRow = personaPage.getByTestId('apikey-row').filter({ hasText: keyLabel }).first();
    await expect(createdRow).toBeVisible();
    await createdRow.getByTestId('apikey-revoke').click();
    await expect(createdRow.getByTestId('apikey-status-pill')).toContainText('Revoked');

    expect(pageErrors).toEqual([]);
  });
});

test.describe('S17 Models and inference (/models) — viewer@acme.test', () => {
  test.use({ personaEmail: 'viewer@acme.test' });

  test('WEB-MODELS AC4: hides engine key and API key management for viewer', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    await personaPage.goto(`${targetBase}/models`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-models-viewer',
      persona: 'viewer@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-models')).toBeVisible();
    await expect(personaPage.getByTestId('shell-forbidden')).toHaveCount(0);
    await expect(personaPage.getByTestId('models-profiles-tab')).toBeVisible();
    await expect(personaPage.getByTestId('engine-add-key')).toHaveCount(0);
    await expect(personaPage.getByTestId('apikey-create')).toHaveCount(0);
    await expect(personaPage.getByTestId('apikey-revoke')).toHaveCount(0);
    expect(pageErrors).toEqual([]);
  });
});
