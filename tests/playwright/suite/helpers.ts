// Ticket: VER-PW-JOURNEYS
import fs from 'node:fs';
import path from 'node:path';
import type { Locator, Page, TestInfo } from '@playwright/test';
import { expect } from '@playwright/test';
import YAML from 'yaml';
import { REPO_ROOT, resolveBaseURL } from '../playwright.config.js';
import { annotateCase } from '../fixtures/personas.js';

export interface ScreenCase {
  id: string;
  route: string;
  title: string;
  clients: string;
  ready: string;
}

export interface ClickableCase {
  screen: string;
  route: string;
  testid: string;
  expect: string;
  persona: string;
}

interface RawScreensCatalog {
  screens?: ScreenCase[];
}

interface RawClickablesCatalog {
  clickables?: ClickableCase[];
}

export const SCREENS_CATALOG_PATH = path.join(
  REPO_ROOT,
  'tests',
  'plan',
  'cases',
  'ui',
  'screens.yaml',
);

export const CLICKABLES_CATALOG_PATH = path.join(
  REPO_ROOT,
  'tests',
  'plan',
  'cases',
  'ui',
  'clickables.yaml',
);

/** Canonical Acme seeded entity ULIDs from seed/manifests/ (overridable via env). */
export const SEED_IDS = {
  accountAcmeId: process.env.SEED_ACCOUNT_ACME_ID?.trim() || '01J0000000000000000000ACME',
  ownerUserId: process.env.SEED_OWNER_USER_ID?.trim() || '01J00000000000000000ACME01',
  botId: process.env.SEED_BOT_ID?.trim() || '01J0SEED0000000000000B0T01',
  conversationId: process.env.SEED_CONVERSATION_ID?.trim() || '01J0SEED000000000000C0NV01',
  channelId: process.env.SEED_CHANNEL_ID?.trim() || '01J0SEED0000000000000CH001',
  computerId: process.env.SEED_COMPUTER_ID?.trim() || '01J0SEED000000000000CMP001',
  approvalId: process.env.SEED_APPROVAL_ID?.trim() || '01J0SEED000000000000APR001',
  deviceId: process.env.SEED_DEVICE_ID?.trim() || '01J0SEED000000000000DEV001',
  boardId: process.env.SEED_BOARD_ID?.trim() || '01J0SEED000000000000BRD001',
  topicId: process.env.SEED_TOPIC_ID?.trim() || '01J0SEED000000000000BTP001',
  dmId: process.env.SEED_DM_ID?.trim() || '01J0SEED000000000000DMC001',
  runId: process.env.SEED_RUN_ID?.trim() || '01J0SEED000000000000RVN002',
  routineId: process.env.SEED_ROUTINE_ID?.trim() || '01J0SEED000000000000RTN001',
  fireId: process.env.SEED_FIRE_ID?.trim() || '3f7e1c2b9a4d8e0f1a2b3c4d5e6f7a01',
} as const;

/** Canonical root data-testid for every Web screen S01-S51 (apps/web/src/app/routes.ts). */
export const SCREEN_ROOT_TESTIDS: Readonly<Record<string, string>> = {
  S01: 'screen-login',
  S02: 'screen-roster',
  S03: 'screen-chat',
  S04: 'screen-approval-cards',
  S05: 'screen-bot-panel',
  S06: 'screen-create-bot',
  S07: 'screen-live-computer',
  S08: 'screen-terminal-files',
  S09: 'screen-teach',
  S10: 'screen-approvals',
  S11: 'screen-routines',
  S12: 'screen-skills',
  S13: 'screen-plugins',
  S14: 'screen-mcp',
  S15: 'screen-companions',
  S16: 'screen-devices',
  S17: 'screen-models',
  S18: 'screen-memory',
  S19: 'screen-channel',
  S20: 'screen-audit',
  S21: 'system-health-page',
  S22: 'screen-settings',
  S23: 'screen-portal-billing',
  S24: 'screen-portal-plan',
  S25: 'screen-portal-members',
  S26: 'screen-portal-sso',
  S27: 'screen-portal-policies',
  S28: 'screen-portal-publisher',
  S29: 'screen-operator',
  S30: 'screen-link',
  S31: 'screen-assignments',
  S32: 'screen-credentials',
  S33: 'screen-knowledge',
  S34: 'screen-browser-backends',
  S35: 'screen-research',
  S36: 'screen-storage',
  S37: 'screen-integrations',
  S38: 'screen-model-profiles',
  S39: 'screen-platform-maintenance',
  S40: 'screen-platform-admins',
  S41: 'screen-platform-secrets',
  S42: 'screen-platform-otel',
  S43: 'screen-platform-bifrost',
  S44: 'screen-settings-profile',
  S45: 'screen-portal-token-policies',
  S46: 'screen-prompts',
  S47: 'screen-boards',
  S48: 'screen-board-topic',
  S49: 'screen-agent-dms',
  S50: 'screen-kv-calendar',
  S51: 'screen-run-transfer',
  S52: 'screen-platform-orgs',
  S53: 'screen-platform-audit',
  S54: 'screen-team-inference',
  S55: 'screen-my-byok-models',
  S56: 'screen-platform-plans',
  S57: 'screen-platform-users',
  S58: 'screen-platform-models',
  S59: 'screen-device-details',
  S60: 'screen-platform-pipeline-prompts',
  S61: 'screen-team-permissions',
  S62: 'screen-platform-jev-routing',
  S63: 'screen-team-jev-routing',
};

const OPERATOR_SCREENS = new Set([
  'S29',
  'S39',
  'S40',
  'S41',
  'S42',
  'S43',
  'S52',
  'S53',
  'S56',
  'S57',
  'S58',
  'S60',
  'S62',
]);

export function loadScreensCatalog(
  filePath: string = SCREENS_CATALOG_PATH,
): ScreenCase[] {
  const parsed = YAML.parse(fs.readFileSync(filePath, 'utf8')) as RawScreensCatalog | null;
  if (!parsed || !Array.isArray(parsed.screens) || parsed.screens.length === 0) {
    throw new Error(`No screens found in ${filePath}`);
  }
  return parsed.screens.filter((s) => s.clients.includes('W'));
}

export function loadClickablesCatalog(
  filePath: string = CLICKABLES_CATALOG_PATH,
): ClickableCase[] {
  const parsed = YAML.parse(fs.readFileSync(filePath, 'utf8')) as RawClickablesCatalog | null;
  if (!parsed || !Array.isArray(parsed.clickables) || parsed.clickables.length === 0) {
    throw new Error(`No clickables found in ${filePath}`);
  }
  return parsed.clickables;
}

export function resolveRoute(routeTemplate: string): string {
  return routeTemplate
    .replaceAll(':botId', SEED_IDS.botId)
    .replaceAll(':conversationId', SEED_IDS.conversationId)
    .replaceAll(':channelId', SEED_IDS.channelId)
    .replaceAll(':computerId', SEED_IDS.computerId)
    .replaceAll(':boardId', SEED_IDS.boardId)
    .replaceAll(':topicId', SEED_IDS.topicId)
    .replaceAll(':dmId', SEED_IDS.dmId)
    .replaceAll(':runId', SEED_IDS.runId)
    .replaceAll(':routineId', SEED_IDS.routineId)
    .replaceAll(':fireId', SEED_IDS.fireId)
    .replaceAll(':deviceId', SEED_IDS.deviceId)
    .replaceAll('$deviceId', SEED_IDS.deviceId);
}

export function resolveTargetBaseURL(baseURL?: string): string {
  return (baseURL || resolveBaseURL()).replace(/\/+$/, '');
}

/**
 * Returns the authentication context for loading a screen in screens.spec.ts:
 * - `'anonymous'` for unauthenticated public routes (`/login`, `/health`)
 * - `'operator@hugo.test'` for platform operator routes (`S29`, `S39`-`S43`)
 * - `'owner@acme.test'` for tenant workspace and portal routes
 */
export function screenPersonaFor(screen: ScreenCase): string | 'anonymous' {
  if (screen.id === 'S01' || screen.id === 'S21') {
    return 'anonymous';
  }
  if (OPERATOR_SCREENS.has(screen.id)) {
    return 'operator@hugo.test';
  }
  return 'owner@acme.test';
}

/**
 * Returns the authentication context for exercising a clickable in clicks.spec.ts.
 * `/login` clickables run signed-out; `/auth/app-complete` runs as `owner@acme.test`.
 */
export function clickableAuthFor(item: ClickableCase): string | 'anonymous' {
  if (item.screen === 'S01' && item.route === '/login') {
    return 'anonymous';
  }
  return item.persona || 'owner@acme.test';
}

export function clickableKey(screen: string, testid: string): string {
  return `${screen}:${testid}`;
}

/**
 * Resolves a concrete or parameterized SCREENS.md testid to a Playwright Locator.
 * Supports `<placeholder>` suffixes (e.g. `research-bundle-row-<id>`) and `*` globs.
 */
export function locateClickable(page: Page, testid: string): Locator {
  const placeholderIdx = testid.indexOf('<');
  if (placeholderIdx > 0) {
    const prefix = testid.slice(0, placeholderIdx);
    return page.locator(`[data-testid^="${prefix}"]`).first();
  }
  if (testid.endsWith('*')) {
    const prefix = testid.slice(0, -1);
    return page.locator(`[data-testid^="${prefix}"]`).first();
  }
  return page.getByTestId(testid).first();
}

export async function attachCaseScreenshot(
  page: Page,
  testInfo: TestInfo,
  slug: string,
): Promise<void> {
  if (page.isClosed()) {
    return;
  }
  const safeSlug = slug.replace(/[^a-z0-9._-]+/gi, '-').toLowerCase();
  const shotPath = testInfo.outputPath(`${safeSlug}.png`);
  await page.screenshot({ path: shotPath, fullPage: true });
  await testInfo.attach('screenshot', {
    path: shotPath,
    contentType: 'image/png',
  });
}

export async function assertScreenReady(
  page: Page,
  screenId: string,
  expectedRootTestId?: string,
): Promise<void> {
  const rootTestId = expectedRootTestId || SCREEN_ROOT_TESTIDS[screenId];
  if (!rootTestId) {
    throw new Error(`No root data-testid registered for screen ${screenId}`);
  }
  const root = page.getByTestId(rootTestId);
  await expect(root, `screen ${screenId} root [${rootTestId}] should be visible`).toBeVisible();
  await expect(page.getByTestId('ui-version')).toBeVisible();
  await expect(page.getByTestId('shell-forbidden')).toHaveCount(0);
  await expect(root.locator('[data-state="loading"]')).toHaveCount(0);
  await expect(root.locator('[data-state="error"]')).toHaveCount(0);
  await expect(root.locator('[data-state="offline"]')).toHaveCount(0);
}

export function recordCaseMetadata(
  testInfo: TestInfo,
  caseId: string,
  persona: string,
  url: string,
): void {
  annotateCase(testInfo, {
    caseId,
    persona,
    url,
    area: 'web',
  });
}
