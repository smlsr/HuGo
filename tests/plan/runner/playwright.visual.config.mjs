import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..', '..', '..');

const playwrightRequire = createRequire(
  path.join(REPO_ROOT, 'tests', 'playwright', 'package.json'),
);
const { chromium, defineConfig, devices } = playwrightRequire('@playwright/test');

const baseURL = (process.env.HUGO_BASE_URL?.trim() || 'https://hugo.localtest.me').replace(/\/+$/, '');
const hugoEnv = (process.env.HUGO_ENV ?? 'local').trim().toLowerCase();
const ignoreOverride = process.env.PLAYWRIGHT_IGNORE_HTTPS_ERRORS?.trim().toLowerCase();
const ignoreHTTPSErrors =
  ignoreOverride === '1' || ignoreOverride === 'true'
    ? true
    : ignoreOverride === '0' || ignoreOverride === 'false'
      ? false
      : hugoEnv === '' || hugoEnv === 'local' || hugoEnv === 'ci' || hugoEnv === 'dev';

function resolveChromiumLaunchOptions() {
  const explicit = process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH?.trim();
  if (explicit) {
    return { executablePath: explicit, args: ['--no-sandbox', '--disable-dev-shm-usage'] };
  }
  try {
    const bundled = chromium.executablePath();
    if (bundled && fs.existsSync(bundled)) {
      return {};
    }
  } catch {
    // Fall through to system browser candidates.
  }
  const candidates = [
    '/opt/google/chrome/google-chrome',
    '/usr/bin/google-chrome-stable',
    '/usr/bin/google-chrome',
    '/usr/bin/chromium',
    '/usr/bin/chromium-browser',
  ];
  const found = candidates.find((candidate) => fs.existsSync(candidate));
  return found ? { executablePath: found, args: ['--no-sandbox', '--disable-dev-shm-usage'] } : {};
}

const chromiumLaunchOptions = resolveChromiumLaunchOptions();

const chromiumProject = {
  name: 'chromium',
  use: {
    ...devices['Desktop Chrome'],
    ...(chromiumLaunchOptions.executablePath ? { launchOptions: chromiumLaunchOptions } : {}),
  },
};
const firefoxProject = {
  name: 'firefox',
  use: { ...devices['Desktop Firefox'] },
};
const webkitProject = {
  name: 'webkit',
  use: { ...devices['Desktop Safari'] },
};

const allBrowsers = process.env.PW_ALL_BROWSERS === '1';
const requestedProject = (process.env.PW_PROJECT ?? '').trim().toLowerCase();
let projects;
if (allBrowsers) {
  projects = [chromiumProject, firefoxProject, webkitProject];
} else if (requestedProject === 'firefox') {
  projects = [firefoxProject];
} else if (requestedProject === 'webkit') {
  projects = [webkitProject];
} else {
  projects = [chromiumProject];
}

export default defineConfig({
  testDir: path.resolve(REPO_ROOT, 'tests', 'visual'),
  testMatch: /.*\.spec\.ts$/,
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 1 : 0,
  workers: process.env.PLAYWRIGHT_WORKERS ? Number(process.env.PLAYWRIGHT_WORKERS) : 2,
  timeout: 45_000,
  expect: {
    timeout: 10_000,
  },
  outputDir: path.resolve(
    process.env.PLAYWRIGHT_ARTIFACTS_DIR?.trim() ||
      path.join(REPO_ROOT, 'tests', 'playwright', 'test-results'),
  ),
  reporter: [['list']],
  use: {
    baseURL,
    ignoreHTTPSErrors,
    screenshot: 'on',
    trace: 'retain-on-failure',
    video: 'off',
  },
  projects,
});
