// Ticket: VER-A11Y-VISUAL
import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { test, expect, type BrowserContext, type Page } from '@playwright/test';
import {
  BASELINES_PATH,
  REPO_ROOT,
  VISUAL_THEMES,
  WEB_SCREENS,
  acquireVisualTarget,
  annotateVisualCase,
  emitVisualEvent,
  loadExpectedThemePalettes,
  navigateToVisualScreen,
  openVisualPersonaContext,
  resolveBaselinesPath,
  type ThemeTokenPalette,
  type VisualPersona,
  type VisualScreenSpec,
  type VisualTheme,
} from './screens';

interface VisualScreenBaseline {
  readonly screenId: string;
  readonly slug: string;
  readonly route: string;
  readonly rootTestId: string;
  readonly theme: VisualTheme;
  readonly palette: ThemeTokenPalette;
  readonly landmarks: readonly string[];
  readonly hasVersionFooter: boolean;
  readonly hasStatusLabel: boolean;
  readonly headingCount: number;
  readonly layoutFingerprint: string;
}

interface VisualBaselineManifest {
  readonly schemaVersion: 1;
  readonly viewport: { readonly width: number; readonly height: number };
  readonly themes: readonly VisualTheme[];
  readonly screenCount: number;
  readonly entries: Record<string, VisualScreenBaseline>;
}

const VISUAL_VIEWPORT = { width: 1280, height: 800 } as const;
const PNG_MAGIC = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function baselineKey(screenId: string, theme: VisualTheme): string {
  return `${screenId}:${theme}`;
}

function assertValidPngBuffer(buf: Buffer, label: string): void {
  expect(buf.length, `${label}: screenshot PNG must be non-empty`).toBeGreaterThan(256);
  expect(
    buf.subarray(0, 8).equals(PNG_MAGIC),
    `${label}: screenshot buffer must begin with valid PNG signature`,
  ).toBe(true);
}

async function applyTheme(page: Page, theme: VisualTheme): Promise<void> {
  await page.evaluate((nextTheme) => {
    document.documentElement.dataset.theme = nextTheme;
  }, theme);
  await page.emulateMedia({
    reducedMotion: 'reduce',
    colorScheme: theme === 'light' ? 'light' : 'dark',
    forcedColors: 'none',
  });
}

async function captureScreenBaseline(
  page: Page,
  screen: VisualScreenSpec,
  theme: VisualTheme,
): Promise<VisualScreenBaseline> {
  const captured = await page.evaluate(
    ({ expectedRootTestId, expectedTheme }) => {
      const rootStyle = window.getComputedStyle(document.documentElement);
      const readVar = (name: string): string => {
        const value = rootStyle.getPropertyValue(name).trim().toUpperCase();
        if (/^#[0-9A-F]{3}$/.test(value)) {
          return `#${value[1]}${value[1]}${value[2]}${value[2]}${value[3]}${value[3]}`;
        }
        return value;
      };

      const palette = {
        colorScheme: rootStyle.colorScheme.trim(),
        surfaceCanvas: readVar('--hugo-surface-canvas'),
        surfaceCard: readVar('--hugo-surface-card'),
        inkPrimary: readVar('--hugo-ink-primary'),
        inkSecondary: readVar('--hugo-ink-secondary'),
        inkFocusRing: readVar('--hugo-ink-focus-ring'),
        statusOk: readVar('--hugo-status-ok'),
        statusError: readVar('--hugo-status-error'),
      };

      const landmarkSet = new Set<string>();
      const tagToLandmark: Record<string, string> = {
        HEADER: 'banner',
        NAV: 'navigation',
        MAIN: 'main',
        FOOTER: 'contentinfo',
      };
      for (const el of Array.from(document.querySelectorAll('header, nav, main, footer, [role]'))) {
        const explicitRole = el.getAttribute('role');
        const mapped = explicitRole ?? tagToLandmark[el.tagName];
        if (mapped && ['banner', 'navigation', 'main', 'contentinfo'].includes(mapped)) {
          landmarkSet.add(mapped);
        }
      }

      const rootEl = document.querySelector(`[data-testid="${expectedRootTestId}"]`);
      const versionEl = document.querySelector('[data-testid="ui-version"]');
      const statusEls = Array.from(document.querySelectorAll('[role="status"], [data-tone]'));
      const hasStatusLabel =
        statusEls.length > 0 &&
        statusEls.every((el) => (el.textContent ?? '').trim().length > 0);
      const headingCount = document.querySelectorAll('h1, h2, h3').length;

      // Quantize geometry to an 8px grid and scrub volatile text (versions/ULIDs) so the
      // structural+visual layout digest stays deterministic across Linux/macOS Chromium builds.
      const quantize = (n: number): number => Math.round(n / 8) * 8;
      const structureNodes = Array.from(
        document.querySelectorAll('header, nav, main, section[data-testid], footer, h1, [role="status"], button[data-testid], a[data-testid]'),
      ).map((el) => {
        const rect = el.getBoundingClientRect();
        const st = window.getComputedStyle(el);
        const testId = el.getAttribute('data-testid') ?? '';
        const isVersionLabel = testId === 'ui-version';
        const isVersionFooterChild =
          el.tagName !== 'FOOTER' &&
          Boolean(el.closest('footer, [data-testid="app-version-footer"]'));
        const volatileX =
          isVersionLabel || testId === 'about-dialog-open' || isVersionFooterChild;
        const volatileW = isVersionLabel;
        return {
          tag: el.tagName.toLowerCase(),
          role: el.getAttribute('role') ?? '',
          testId,
          tone: el.getAttribute('data-tone') ?? '',
          x: volatileX ? 0 : quantize(rect.x),
          y: quantize(rect.y),
          w: volatileW ? 0 : quantize(rect.width),
          h: quantize(rect.height),
          color: st.color,
          bg: st.backgroundColor,
        };
      });

      return {
        theme: document.documentElement.dataset.theme ?? expectedTheme,
        hasRoot: Boolean(rootEl),
        hasVersionFooter: Boolean(versionEl && (versionEl.textContent ?? '').trim().length > 0),
        hasStatusLabel,
        headingCount,
        palette,
        landmarks: Array.from(landmarkSet).sort(),
        structurePayload: JSON.stringify({
          theme: expectedTheme,
          palette,
          landmarks: Array.from(landmarkSet).sort(),
          nodes: structureNodes,
        }),
      };
    },
    { expectedRootTestId: screen.testId, expectedTheme: theme },
  );

  expect(captured.hasRoot, `${screen.id} (${theme}): root [data-testid="${screen.testId}"] missing`).toBe(true);
  expect(captured.hasVersionFooter, `${screen.id} (${theme}): ui-version footer missing`).toBe(true);

  const layoutFingerprint = crypto
    .createHash('sha256')
    .update(captured.structurePayload)
    .digest('hex')
    .slice(0, 16);

  return {
    screenId: screen.id,
    slug: screen.slug,
    route: screen.route,
    rootTestId: screen.testId,
    theme,
    palette: captured.palette,
    landmarks: captured.landmarks,
    hasVersionFooter: captured.hasVersionFooter,
    hasStatusLabel: captured.hasStatusLabel,
    headingCount: captured.headingCount,
    layoutFingerprint,
  };
}

function diffBaseline(
  expected: VisualScreenBaseline,
  actual: VisualScreenBaseline,
  checkLayoutDigest: boolean,
): string[] {
  const diffs: string[] = [];
  if (expected.rootTestId !== actual.rootTestId) {
    diffs.push(`rootTestId expected=${expected.rootTestId} actual=${actual.rootTestId}`);
  }
  if (expected.theme !== actual.theme) {
    diffs.push(`theme expected=${expected.theme} actual=${actual.theme}`);
  }
  for (const key of Object.keys(expected.palette) as Array<keyof ThemeTokenPalette>) {
    if (expected.palette[key] !== actual.palette[key]) {
      diffs.push(`palette.${key} expected=${expected.palette[key]} actual=${actual.palette[key]}`);
    }
  }
  if (expected.hasVersionFooter !== actual.hasVersionFooter) {
    diffs.push(`hasVersionFooter expected=${expected.hasVersionFooter} actual=${actual.hasVersionFooter}`);
  }
  if (expected.hasStatusLabel !== actual.hasStatusLabel) {
    diffs.push(`hasStatusLabel expected=${expected.hasStatusLabel} actual=${actual.hasStatusLabel}`);
  }
  if (checkLayoutDigest) {
    if (JSON.stringify(expected.landmarks) !== JSON.stringify(actual.landmarks)) {
      diffs.push(`landmarks expected=${JSON.stringify(expected.landmarks)} actual=${JSON.stringify(actual.landmarks)}`);
    }
    if (expected.layoutFingerprint !== actual.layoutFingerprint) {
      diffs.push(`layoutFingerprint expected=${expected.layoutFingerprint} actual=${actual.layoutFingerprint}`);
    }
  }
  return diffs;
}

test.describe('VER-A11Y-VISUAL visual baselines', () => {
  test('VER-A11Y-VISUAL AC1: all W screens match visual baselines across dark, light, and high-contrast themes', async ({
    browser,
    baseURL,
  }, testInfo) => {
    test.setTimeout(120_000);
    const target = await acquireVisualTarget(baseURL);
    const updateMode = process.env.UPDATE_VISUAL_BASELINES === '1';
    const expectedPalettes = loadExpectedThemePalettes();
    const activeBaselinesPath = resolveBaselinesPath(target.mode);
    const liveStrict = target.mode === 'live' && process.env.HUGO_VISUAL_LIVE_STRICT === '1';

    annotateVisualCase(testInfo, {
      caseId: 'ver-a11y-visual-ac1-baselines',
      persona: 'owner@acme.test',
      url: target.baseURL,
      area: 'visual',
    });

    const contexts = new Map<VisualPersona, BrowserContext>();
    const pages = new Map<VisualPersona, Page>();
    const capturedEntries: Record<string, VisualScreenBaseline> = {};
    const pageErrors: string[] = [];

    try {
      let existingManifest: VisualBaselineManifest | null = null;
      if (!updateMode) {
        if (target.mode === 'hermetic' || liveStrict) {
          expect(
            fs.existsSync(activeBaselinesPath),
            `Missing ${target.mode} visual baseline file ${activeBaselinesPath} (run with UPDATE_VISUAL_BASELINES=1${target.mode === 'live' ? ' HUGO_VISUAL_MODE=live' : ''} to generate)`,
          ).toBe(true);
          existingManifest = JSON.parse(
            fs.readFileSync(activeBaselinesPath, 'utf8'),
          ) as VisualBaselineManifest;
        } else if (fs.existsSync(activeBaselinesPath)) {
          existingManifest = JSON.parse(
            fs.readFileSync(activeBaselinesPath, 'utf8'),
          ) as VisualBaselineManifest;
        }
      }

      for (const screen of WEB_SCREENS) {
        let page = pages.get(screen.persona);
        if (!page) {
          const ctx = await openVisualPersonaContext(
            browser,
            screen.persona,
            target.baseURL,
            target.mode,
            VISUAL_VIEWPORT,
          );
          contexts.set(screen.persona, ctx);
          page = await ctx.newPage();
          page.on('pageerror', (err) => pageErrors.push(`${screen.id}: ${err.message}`));
          pages.set(screen.persona, page);
        }

        await navigateToVisualScreen(page, target, screen);

        for (const theme of VISUAL_THEMES) {
          await applyTheme(page, theme);
          const actual = await captureScreenBaseline(page, screen, theme);

          // Verify real design tokens from packages/tokens/dist/tokens.css apply in Chromium.
          expect(
            actual.palette,
            `${screen.id} (${theme}) computed palette must match packages/tokens/dist/tokens.css`,
          ).toEqual(expectedPalettes[theme]);

          // Capture a real PNG screenshot through Chromium and verify valid PNG output.
          const shot = await page.screenshot({ animations: 'disabled' });
          assertValidPngBuffer(shot, `${screen.id}:${theme}`);

          const key = baselineKey(screen.id, theme);
          capturedEntries[key] = actual;

          if (!updateMode && existingManifest) {
            const baseline = existingManifest.entries[key];
            expect(baseline, `Missing baseline entry for ${key}`).toBeDefined();
            const strictDigest = target.mode === 'hermetic' || liveStrict;
            const diffs = diffBaseline(baseline!, actual, strictDigest);
            expect(diffs, `Visual regression detected for ${key}`).toEqual([]);
          }
        }
      }

      if (updateMode) {
        const nextManifest: VisualBaselineManifest = {
          schemaVersion: 1,
          viewport: VISUAL_VIEWPORT,
          themes: VISUAL_THEMES,
          screenCount: WEB_SCREENS.length,
          entries: capturedEntries,
        };
        fs.mkdirSync(path.dirname(activeBaselinesPath), { recursive: true });
        fs.writeFileSync(activeBaselinesPath, `${JSON.stringify(nextManifest, null, 2)}\n`, 'utf8');
      }

      expect(pageErrors, 'Zero uncaught page errors across all W screens').toEqual([]);
      expect(Object.keys(capturedEntries).length).toBe(WEB_SCREENS.length * VISUAL_THEMES.length);

      emitVisualEvent({
        outcome: 'passed',
        msg: `verified ${Object.keys(capturedEntries).length} visual baselines (${target.mode})`,
      });
    } finally {
      for (const ctx of contexts.values()) {
        await ctx.close();
      }
      await target.dispose();
    }
  });

  test('VER-A11Y-VISUAL AC3: visual baseline coverage matches docs/spec/SCREENS.md and tests/plan/cases/ui/screens.yaml', async () => {
    const screensSpec = fs.readFileSync(path.join(REPO_ROOT, 'docs', 'spec', 'SCREENS.md'), 'utf8');
    const specMatches = Array.from(
      screensSpec.matchAll(/^## (S\d{2}) .+\n\n- Route: [^\n]+ · Clients: ([FW]+)/gm),
    );
    const specWebIds = specMatches
      .filter((m) => (m[2] ?? '').includes('W'))
      .map((m) => m[1]!)
      .sort();

    const planYaml = fs.readFileSync(
      path.join(REPO_ROOT, 'tests', 'plan', 'cases', 'ui', 'screens.yaml'),
      'utf8',
    );
    const planIds = Array.from(planYaml.matchAll(/^- id: (S\d{2})$/gm))
      .map((m) => m[1]!)
      .sort();

    const catalogIds = WEB_SCREENS.map((s) => s.id).sort();
    expect(catalogIds).toEqual(specWebIds);
    expect(catalogIds).toEqual(planIds);

    expect(fs.existsSync(BASELINES_PATH)).toBe(true);
    const manifest = JSON.parse(fs.readFileSync(BASELINES_PATH, 'utf8')) as VisualBaselineManifest;
    expect(manifest.screenCount).toBe(specWebIds.length);
    expect(Object.keys(manifest.entries).length).toBe(specWebIds.length * VISUAL_THEMES.length);

    for (const id of specWebIds) {
      const dark = manifest.entries[baselineKey(id, 'dark')];
      const light = manifest.entries[baselineKey(id, 'light')];
      const hc = manifest.entries[baselineKey(id, 'high-contrast')];
      expect(dark, `missing dark baseline for ${id}`).toBeDefined();
      expect(light, `missing light baseline for ${id}`).toBeDefined();
      expect(hc, `missing high-contrast baseline for ${id}`).toBeDefined();
      expect(dark!.palette.surfaceCanvas).not.toBe(light!.palette.surfaceCanvas);
      expect(dark!.palette.surfaceCanvas).not.toBe(hc!.palette.surfaceCanvas);
    }
  });

  test('VER-A11Y-VISUAL AC4: visual baseline diff deterministically detects theme or layout regression', async ({
    browser,
    baseURL,
  }) => {
    const target = await acquireVisualTarget(baseURL);
    const rosterScreen = WEB_SCREENS.find((s) => s.id === 'S02')!;
    const ctx = await openVisualPersonaContext(
      browser,
      rosterScreen.persona,
      target.baseURL,
      target.mode,
      VISUAL_VIEWPORT,
    );
    const page = await ctx.newPage();

    try {
      await navigateToVisualScreen(page, target, rosterScreen);
      await applyTheme(page, 'dark');

      const activeBaselinesPath = resolveBaselinesPath(target.mode);
      const cleanCapture = await captureScreenBaseline(page, rosterScreen, 'dark');
      let expectedBaseline: VisualScreenBaseline = cleanCapture;
      if (fs.existsSync(activeBaselinesPath)) {
        const manifest = JSON.parse(
          fs.readFileSync(activeBaselinesPath, 'utf8'),
        ) as VisualBaselineManifest;
        expectedBaseline = manifest.entries[baselineKey('S02', 'dark')] ?? cleanCapture;
      }

      // Mutate a design token in the live DOM and verify baseline diff catches the regression.
      await page.evaluate(() => {
        document.documentElement.style.setProperty('--hugo-surface-canvas', '#FF00FF');
      });
      const regressed = await captureScreenBaseline(page, rosterScreen, 'dark');
      const diffs = diffBaseline(expectedBaseline, regressed, true);
      expect(diffs.length).toBeGreaterThan(0);
      expect(diffs.some((d) => d.includes('palette.surfaceCanvas'))).toBe(true);
    } finally {
      await ctx.close();
      await target.dispose();
    }
  });
});
