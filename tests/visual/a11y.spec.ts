// Ticket: VER-A11Y-VISUAL
import { test, expect, type BrowserContext, type Page } from '@playwright/test';
import { assertNoSeriousViolations, runAxeAudit } from './axe_engine';
import {
  VISUAL_THEMES,
  WEB_SCREENS,
  acquireVisualTarget,
  annotateVisualCase,
  buildScreenUrl,
  emitVisualEvent,
  openVisualPersonaContext,
  startHermeticVisualServer,
  type VisualPersona,
  type VisualTheme,
} from './screens';

const A11Y_VIEWPORT = { width: 1280, height: 800 } as const;

async function setTheme(page: Page, theme: VisualTheme): Promise<void> {
  await page.evaluate((nextTheme) => {
    document.documentElement.dataset.theme = nextTheme;
  }, theme);
  await page.emulateMedia({
    reducedMotion: 'reduce',
    colorScheme: theme === 'light' ? 'light' : 'dark',
  });
}

test.describe('VER-A11Y-VISUAL accessibility checks', () => {
  test('VER-A11Y-VISUAL AC1: axe reports zero serious or critical violations across every W screen and theme', async ({
    browser,
    baseURL,
  }, testInfo) => {
    test.setTimeout(120_000);
    const target = await acquireVisualTarget(baseURL);

    annotateVisualCase(testInfo, {
      caseId: 'ver-a11y-visual-ac1-axe',
      persona: 'owner@acme.test',
      url: target.baseURL,
      area: 'accessibility',
    });

    const contexts = new Map<VisualPersona, BrowserContext>();
    const pages = new Map<VisualPersona, Page>();
    let auditedRuns = 0;

    try {
      for (const screen of WEB_SCREENS) {
        let page = pages.get(screen.persona);
        if (!page) {
          const ctx = await openVisualPersonaContext(
            browser,
            screen.persona,
            target.baseURL,
            target.mode,
            A11Y_VIEWPORT,
          );
          contexts.set(screen.persona, ctx);
          page = await ctx.newPage();
          pages.set(screen.persona, page);
        }

        const screenUrl = buildScreenUrl(target.baseURL, screen, target.mode);
        const resp = await page.goto(screenUrl, { waitUntil: 'domcontentloaded' });
        expect(resp, `${screen.id} response must exist`).not.toBeNull();
        expect(resp!.status(), `${screen.id} HTTP status`).toBeLessThan(400);
        await expect(page.getByTestId(screen.testId)).toBeVisible();

        for (const theme of VISUAL_THEMES) {
          await setTheme(page, theme);
          const result = await runAxeAudit(page);
          assertNoSeriousViolations(result, `${screen.id} (${screen.route})`);
          expect(result.passes).toContain('hugo-status-not-color-alone');
          expect(result.passes).toContain('color-contrast');
          auditedRuns += 1;
        }
      }

      expect(auditedRuns).toBe(WEB_SCREENS.length * VISUAL_THEMES.length);
      emitVisualEvent({
        outcome: 'passed',
        msg: `axe passed ${auditedRuns} screen-theme audits with zero serious/critical violations (${target.mode})`,
      });
    } finally {
      for (const ctx of contexts.values()) {
        await ctx.close();
      }
      await target.dispose();
    }
  });

  test('VER-A11Y-VISUAL AC2: status shown by colour alone fails axe on that exact element', async ({
    browser,
  }, testInfo) => {
    const fixtureServer = await startHermeticVisualServer();
    const ctx = await browser.newContext({
      baseURL: fixtureServer.baseURL,
      viewport: A11Y_VIEWPORT,
      reducedMotion: 'reduce',
    });
    const page = await ctx.newPage();

    annotateVisualCase(testInfo, {
      caseId: 'ver-a11y-visual-ac2-color-only-status',
      persona: 'owner@acme.test',
      url: `${fixtureServer.baseURL}/a11y-fixture/color-only-status`,
      area: 'accessibility',
    });

    try {
      await page.goto(`${fixtureServer.baseURL}/a11y-fixture/color-only-status`, {
        waitUntil: 'domcontentloaded',
      });

      const failedAudit = await runAxeAudit(page);
      expect(failedAudit.seriousOrCritical.length).toBeGreaterThan(0);

      const statusViolation = failedAudit.seriousOrCritical.find(
        (v) => v.id === 'hugo-status-not-color-alone',
      );
      expect(
        statusViolation,
        'Expected serious hugo-status-not-color-alone violation on colour-only status elements',
      ).toBeDefined();
      expect(statusViolation!.impact).toBe('serious');

      const targets = statusViolation!.nodes.flatMap((n) => n.target);
      expect(targets).toContain('[data-testid="color-only-status"]');
      expect(targets).toContain('[data-testid="color-only-sr-status"]');

      expect(() =>
        assertNoSeriousViolations(failedAudit, 'color-only-status fixture'),
      ).toThrow(/color-only-status/);

      // Remediation check: once both status elements display visible text labels, axe passes cleanly.
      await page.evaluate(() => {
        const dot = document.querySelector('[data-testid="color-only-status"]') as HTMLElement | null;
        if (dot) {
          dot.style.width = 'auto';
          dot.style.height = 'auto';
          dot.style.padding = '2px 8px';
          dot.style.backgroundColor = '#38181A';
          dot.style.color = '#F87171';
          dot.textContent = 'Offline';
        }
        const srDot = document.querySelector('[data-testid="color-only-sr-status"]') as HTMLElement | null;
        if (srDot) {
          srDot.style.width = 'auto';
          srDot.style.height = 'auto';
          srDot.style.padding = '2px 8px';
          srDot.style.backgroundColor = '#33260E';
          srDot.style.color = '#F5B841';
          srDot.textContent = 'Needs approval';
        }
      });

      const remediatedAudit = await runAxeAudit(page);
      assertNoSeriousViolations(remediatedAudit, 'remediated status fixture');
      expect(remediatedAudit.passes).toContain('hugo-status-not-color-alone');
    } finally {
      await ctx.close();
      await fixtureServer.close();
    }
  });
});
