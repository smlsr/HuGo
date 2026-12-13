// Ticket: VER-PW-JOURNEYS
import { expect, test } from '../fixtures/personas.js';
import { shouldIgnoreHTTPSErrors } from '../playwright.config.js';
import {
  CLICK_HANDLERS,
  resolveClickNavigationSuffix,
} from './click-handlers.js';
import { installClickFixture } from './click-fixtures.js';
import {
  SCREEN_ROOT_TESTIDS,
  attachCaseScreenshot,
  clickableAuthFor,
  clickableKey,
  loadClickablesCatalog,
  recordCaseMetadata,
  resolveRoute,
  resolveTargetBaseURL,
  type ClickableCase,
} from './helpers.js';

const allClickables = loadClickablesCatalog();

const anonymousClickables = allClickables.filter((c) => clickableAuthFor(c) === 'anonymous');
const tenantClickables = allClickables.filter((c) => clickableAuthFor(c) === 'owner@acme.test');
const operatorClickables = allClickables.filter((c) => clickableAuthFor(c) === 'operator@hugo.test');

async function executeClickableCase(
  page: import('@playwright/test').Page,
  item: ClickableCase,
  personaLabel: string,
  targetBaseURL: string,
  testInfo: import('@playwright/test').TestInfo,
): Promise<void> {
  const key = clickableKey(item.screen, item.testid);
  const handler = CLICK_HANDLERS[key];
  if (!handler) {
    throw new Error(`Missing clickable handler in CLICK_HANDLERS for ${key}`);
  }

  const resolvedPath = resolveRoute(item.route);
  const suffix = resolveClickNavigationSuffix(item.screen, item.testid);
  const fullURL = `${targetBaseURL}${resolvedPath}${suffix}`;
  const caseId = `suite-click-${item.screen.toLowerCase()}-${item.testid.replace(/[^a-z0-9-]+/gi, '-')}`;
  recordCaseMetadata(testInfo, caseId, personaLabel, fullURL);

  const pageErrors: string[] = [];
  page.on('pageerror', (err) => pageErrors.push(err.message));

  await installClickFixture(page, item.screen, item.testid);

  const resp = await page.goto(fullURL, { waitUntil: 'domcontentloaded' });
  expect(resp?.status() ?? 0).toBeLessThan(400);

  const expectedRoot =
    item.route === '/auth/app-complete'
      ? 'app-auth-status'
      : SCREEN_ROOT_TESTIDS[item.screen];
  if (expectedRoot) {
    await expect(page.getByTestId(expectedRoot)).toBeVisible();
  }

  await handler({ page, item, baseURL: targetBaseURL, testInfo });

  expect(pageErrors).toEqual([]);
  recordCaseMetadata(testInfo, caseId, personaLabel, page.url());
  await attachCaseScreenshot(page, testInfo, caseId);
}

test.describe('VER-PW-JOURNEYS: Every clickable activates and asserts result (clickables.yaml)', () => {
  test('VER-PW-JOURNEYS AC4: every clickable in clickables.yaml maps 1-to-1 to a suite handler', async () => {
    const catalogKeys = new Set(allClickables.map((c) => clickableKey(c.screen, c.testid)));
    const handlerKeys = new Set(Object.keys(CLICK_HANDLERS));

    const missing = [...catalogKeys].filter((k) => !handlerKeys.has(k));
    const orphan = [...handlerKeys].filter((k) => !catalogKeys.has(k));

    expect(missing, `Missing CLICK_HANDLERS entries: ${missing.join(', ')}`).toEqual([]);
    expect(orphan, `Orphan CLICK_HANDLERS entries not in clickables.yaml: ${orphan.join(', ')}`).toEqual([]);
    expect(
      anonymousClickables.length + tenantClickables.length + operatorClickables.length,
    ).toBe(allClickables.length);
  });

  test.describe('signed-out clickables (/login)', () => {
    for (const item of anonymousClickables) {
      test(`VER-PW-JOURNEYS AC1 ${item.screen} ${item.testid}`, async ({
        browser,
        baseURL,
      }, testInfo) => {
        const targetBaseURL = resolveTargetBaseURL(baseURL);
        const context = await browser.newContext({
          baseURL: targetBaseURL,
          ignoreHTTPSErrors: shouldIgnoreHTTPSErrors(),
        });
        const page = await context.newPage();
        try {
          await executeClickableCase(page, item, 'anonymous', targetBaseURL, testInfo);
        } finally {
          await context.close();
        }
      });
    }
  });

  test.describe('tenant clickables (owner@acme.test)', () => {
    test.use({ personaEmail: 'owner@acme.test' });

    for (const item of tenantClickables) {
      test(`VER-PW-JOURNEYS AC1 ${item.screen} ${item.testid}`, async ({
        personaPage: page,
        baseURL,
      }, testInfo) => {
        const targetBaseURL = resolveTargetBaseURL(baseURL);
        await executeClickableCase(page, item, 'owner@acme.test', targetBaseURL, testInfo);
      });
    }
  });

  test.describe('operator clickables (operator@hugo.test)', () => {
    test.use({ personaEmail: 'operator@hugo.test' });

    for (const item of operatorClickables) {
      test(`VER-PW-JOURNEYS AC1 ${item.screen} ${item.testid}`, async ({
        personaPage: page,
        baseURL,
      }, testInfo) => {
        const targetBaseURL = resolveTargetBaseURL(baseURL);
        await executeClickableCase(page, item, 'operator@hugo.test', targetBaseURL, testInfo);
      });
    }
  });
});
