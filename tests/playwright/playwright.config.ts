import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium, defineConfig, devices } from '@playwright/test';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

export const PLAYWRIGHT_ROOT = __dirname;
export const REPO_ROOT = path.resolve(__dirname, '..', '..');
export const AUTH_DIR = path.resolve(
  process.env.PLAYWRIGHT_AUTH_DIR?.trim() || path.join(__dirname, '.auth'),
);

export interface ShardSpec {
  current: number;
  total: number;
}

export function resolveBaseURL(env: NodeJS.ProcessEnv = process.env): string {
  const raw =
    env.PLAYWRIGHT_BASE_URL?.trim() ||
    env.HUGO_BASE_URL?.trim() ||
    'https://hugo.localtest.me';
  return raw.replace(/\/+$/, '');
}

function isLocalHostname(hostname: string): boolean {
  const host = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '');
  return (
    host === 'localhost' ||
    host === '127.0.0.1' ||
    host === '::1' ||
    host.endsWith('.localtest.me') ||
    host === 'localtest.me' ||
    host.endsWith('.localhost') ||
    host.endsWith('.local')
  );
}

export function shouldIgnoreHTTPSErrors(env: NodeJS.ProcessEnv = process.env): boolean {
  const override = env.PLAYWRIGHT_IGNORE_HTTPS_ERRORS?.trim().toLowerCase();
  if (override === '1' || override === 'true') {
    return true;
  }
  if (override === '0' || override === 'false') {
    return false;
  }
  try {
    const parsed = new URL(resolveBaseURL(env));
    if (!isLocalHostname(parsed.hostname)) {
      return false;
    }
  } catch {
    // Fall back to HUGO_ENV check when baseURL is unparseable.
  }
  const hugoEnv = (env.HUGO_ENV ?? 'local').trim().toLowerCase();
  return hugoEnv === '' || hugoEnv === 'local' || hugoEnv === 'ci' || hugoEnv === 'dev';
}

export function parseShard(raw: string | undefined): ShardSpec | null {
  const trimmed = raw?.trim();
  if (!trimmed) {
    return null;
  }
  const match = /^([1-9]\d*)\/([1-9]\d*)$/.exec(trimmed);
  if (!match) {
    throw new Error(
      `Invalid SHARD value "${trimmed}": expected <current>/<total> (for example 1/4)`,
    );
  }
  const current = Number(match[1]);
  const total = Number(match[2]);
  if (current < 1 || current > total) {
    throw new Error(
      `Invalid SHARD value "${trimmed}": current shard must be between 1 and total`,
    );
  }
  return { current, total };
}

function hasCliShardFlag(argv: string[]): boolean {
  return argv.some((arg) => arg === '--shard' || arg.startsWith('--shard='));
}

function resolveChromiumLaunchOptions(): {
  executablePath?: string;
  args?: string[];
} {
  const explicit = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH?.trim();
  if (explicit) {
    return {
      executablePath: explicit,
      args: ['--no-sandbox', '--disable-dev-shm-usage'],
    };
  }
  try {
    const bundled = chromium.executablePath();
    if (bundled && fs.existsSync(bundled)) {
      return {};
    }
  } catch {
    // Fall through to system Chrome/Chromium candidates when bundled browser is absent.
  }

  const candidates = [
    '/opt/google/chrome/google-chrome',
    '/usr/bin/google-chrome-stable',
    '/usr/bin/google-chrome',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
  ];
  const found = candidates.find((candidate) => fs.existsSync(candidate));
  if (found) {
    return {
      executablePath: found,
      args: ['--no-sandbox', '--disable-dev-shm-usage'],
    };
  }
  return {};
}

const baseURL = resolveBaseURL();
const ignoreHTTPSErrors = shouldIgnoreHTTPSErrors();
const envShard = hasCliShardFlag(process.argv) ? null : parseShard(process.env.SHARD);
const jsonOutputFile = path.resolve(
  process.env.PLAYWRIGHT_JSON_OUTPUT?.trim() ||
    path.join(REPO_ROOT, 'verification', 'playwright-results.json'),
);
const htmlOutputFolder = path.resolve(
  process.env.PLAYWRIGHT_HTML_OUTPUT?.trim() || path.join(__dirname, 'playwright-report'),
);
const artifactsDir = path.resolve(
  process.env.PLAYWRIGHT_ARTIFACTS_DIR?.trim() || path.join(__dirname, 'test-results'),
);
const chromiumLaunchOptions = resolveChromiumLaunchOptions();
const testDir = process.env.PLAYWRIGHT_TEST_DIR?.trim() || '.';

export default defineConfig({
  testDir,
  testMatch: /.*\.spec\.ts$/,
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 1 : 0,
  workers: process.env.PLAYWRIGHT_WORKERS ? Number(process.env.PLAYWRIGHT_WORKERS) : 2,
  timeout: 45_000,
  expect: {
    timeout: 10_000,
  },
  ...(envShard ? { shard: envShard } : {}),
  outputDir: artifactsDir,
  reporter: [
    ['list'],
    ['json', { outputFile: jsonOutputFile }],
    ['html', { open: 'never', outputFolder: htmlOutputFolder }],
  ],
  use: {
    baseURL,
    ignoreHTTPSErrors,
    screenshot: 'on',
    trace: 'retain-on-failure',
    video: 'off',
  },
  projects: [
    {
      name: 'chromium',
      use: {
        ...devices['Desktop Chrome'],
        ...(chromiumLaunchOptions.executablePath
          ? { launchOptions: chromiumLaunchOptions }
          : {}),
      },
    },
    {
      name: 'firefox',
      use: {
        ...devices['Desktop Firefox'],
      },
    },
    {
      name: 'webkit',
      use: {
        ...devices['Desktop Safari'],
      },
    },
  ],
});
