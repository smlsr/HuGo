import {
  annotateCase,
  expect,
  test,
} from '../fixtures/personas.js';
import { resolveBaseURL } from '../playwright.config.js';

test.describe('S18 Memory (/bots/:botId/memory) — owner@acme.test', () => {
  test.use({ personaEmail: 'owner@acme.test' });

  test('WEB-MEMORY AC5: exercises memory-save, memory-undo, memory-toggle, memory-layer-tab, and memory-journal-open', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    // Resolve the seeded Atlas bot id via API (fallback to 'atlas' slug if needed).
    let botId = 'atlas';
    const botsResp = await personaPage.request.get(`${targetBase}/api/v1/bots`);
    if (botsResp.status() === 200) {
      const botsBody = (await botsResp.json()) as {
        items?: Array<{ id?: string; name?: string }>;
      };
      const atlas = botsBody.items?.find(
        (b) => b.name?.toLowerCase() === 'atlas' || b.id === 'atlas',
      );
      if (atlas?.id) {
        botId = atlas.id;
      } else if (botsBody.items?.[0]?.id) {
        botId = botsBody.items[0].id;
      }
    }

    await personaPage.goto(`${targetBase}/bots/${encodeURIComponent(botId)}/memory`, {
      waitUntil: 'domcontentloaded',
    });
    annotateCase(testInfo, {
      caseId: 'web-memory-owner',
      persona: 'owner@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-memory')).toBeVisible();
    const editor = personaPage.getByTestId('memory-editor');
    await expect(editor).toBeVisible();

    const originalContent = await editor.inputValue();
    const marker = `\n- playwright verify ${Date.now()}`;
    await editor.fill(`${originalContent}${marker}`);
    await personaPage.getByTestId('memory-save').click();
    await expect(personaPage.getByTestId('memory-save-notice')).toContainText('Saved');

    // Open learning revision changelog / diff drawer (`memory-journal-open`).
    await personaPage.getByTestId('memory-journal-open').click();
    await expect(personaPage.getByTestId('memory-journal-panel')).toBeVisible();

    // Undo restores previous content (`memory-undo`).
    await personaPage.getByTestId('memory-undo').click();
    await expect(personaPage.getByTestId('memory-save-notice')).toContainText(
      'Previous content restored',
    );

    // Toggle bot memory switch (`memory-toggle`) and restore original setting.
    const toggle = personaPage.getByTestId('memory-toggle');
    await toggle.click();
    await expect(personaPage.getByTestId('memory-toggle-notice')).toBeVisible();
    await toggle.click();
    await expect(personaPage.getByTestId('memory-toggle-notice')).toBeVisible();

    // Switch multi-layer knowledge tabs (`memory-layer-tab`).
    const layerTabs = personaPage.getByTestId('memory-layer-tab');
    if ((await layerTabs.count()) === 3) {
      await layerTabs.nth(1).click();
      await layerTabs.nth(2).click();
      await layerTabs.nth(0).click();
    }

    expect(pageErrors).toEqual([]);
  });
});

test.describe('S18 Memory (/bots/:botId/memory) — viewer@acme.test', () => {
  test.use({ personaEmail: 'viewer@acme.test' });

  test('WEB-MEMORY AC4: hides memory-save, memory-undo, and memory-toggle for viewer', async ({
    personaPage,
    baseURL,
  }, testInfo) => {
    const targetBase = (baseURL || resolveBaseURL()).replace(/\/+$/, '');
    const pageErrors: string[] = [];
    personaPage.on('pageerror', (err) => pageErrors.push(err.message));

    await personaPage.goto(`${targetBase}/bots/atlas/memory`, { waitUntil: 'domcontentloaded' });
    annotateCase(testInfo, {
      caseId: 'web-memory-viewer',
      persona: 'viewer@acme.test',
      url: personaPage.url(),
      area: 'web',
    });

    await expect(personaPage.getByTestId('screen-memory')).toBeVisible();
    await expect(personaPage.getByTestId('memory-save')).toHaveCount(0);
    await expect(personaPage.getByTestId('memory-undo')).toHaveCount(0);
    await expect(personaPage.getByTestId('memory-toggle')).toHaveCount(0);
    expect(pageErrors).toEqual([]);
  });
});
