import { execFileSync } from 'node:child_process';
import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createElement } from 'react';
import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import {
  FLEET_TARGETS,
  UI_BUILD_INFO,
  UNREACHABLE,
  fetchFleetHealth,
  formatUptime,
  isUnreachable,
  isVersionMatch,
  mergeWebHealthIntoReport,
  resolveUiBuildInfo,
  unreachableFleetReport,
  type FleetHealthClient,
  type FleetReport,
} from './buildinfo';

const REPO_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../../..');

const GIT_LOCAL_ENV_VARS = [
  'GIT_DIR',
  'GIT_WORK_TREE',
  'GIT_INDEX_FILE',
  'GIT_OBJECT_DIRECTORY',
  'GIT_ALTERNATE_OBJECT_DIRECTORIES',
  'GIT_COMMON_DIR',
];

function ambientBuildinfoEnv(): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env };
  for (const key of GIT_LOCAL_ENV_VARS) {
    delete env[key];
  }
  return env;
}

function cleanSubprocessEnv(overrides: Record<string, string | undefined> = {}): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env };
  for (const key of [
    ...GIT_LOCAL_ENV_VARS,
    'NODE_ENV',
    'VITEST',
    'VITEST_WORKER_ID',
    'VITEST_POOL_ID',
    'BUILDINFO_ROOT',
    'BUILD_NUMBER',
    'GITHUB_RUN_NUMBER',
    'RELEASE_SHA',
    'COMMIT_HASH',
    'GITHUB_SHA',
    'BUILD_DATE',
  ]) {
    delete env[key];
  }
  for (const [k, v] of Object.entries(overrides)) {
    if (v === undefined) {
      delete env[k];
    } else {
      env[k] = v;
    }
  }
  return env;
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('INF-WEB-WORKSPACE buildinfo and health view', () => {
  it('AC1: Given BUILD_NUMBER=184 and a commit, pnpm --filter web build embeds the 5-part version matching make version', () => {
    const commitSha = '9d6463c87ba2689428e5228e939e458c44136826';
    const buildDate = '2026-10-27T14:00:00Z';
    const env = cleanSubprocessEnv({
      BUILD_NUMBER: '184',
      COMMIT_HASH: commitSha,
      BUILD_DATE: buildDate,
    });

    const makeVersion = execFileSync('make', ['--no-print-directory', 'version'], {
      cwd: REPO_ROOT,
      env,
      encoding: 'utf8',
    }).trim();

    expect(makeVersion).toBe('0.1.0.184.9d6463c87');

    const outDir = mkdtempSync(join(tmpdir(), 'hugo-web-ac1-'));
    try {
      execFileSync(
        'pnpm',
        ['--filter', 'web', 'build', '--outDir', outDir, '--emptyOutDir'],
        {
          cwd: REPO_ROOT,
          env,
          encoding: 'utf8',
        },
      );

      const assetsDir = join(outDir, 'assets');
      const jsFiles = readdirSync(assetsDir).filter((name) => name.endsWith('.js'));
      expect(jsFiles.length).toBeGreaterThan(0);

      const bundleContent = jsFiles
        .map((name) => readFileSync(join(assetsDir, name), 'utf8'))
        .join('\n');
      expect(bundleContent).toContain(makeVersion);
      expect(bundleContent).toContain(commitSha);

      const builtHtml = readFileSync(join(outDir, 'index.html'), 'utf8');
      expect(builtHtml).toContain(makeVersion);
      expect(builtHtml).toContain('data-testid="ui-version"');
    } finally {
      rmSync(outDir, { recursive: true, force: true });
    }
  }, 30_000);

  it('AC2: Given no injection and no env, resolveUiBuildInfo returns 0.0.0.0.dev and resolves injected, env, and 3-part stamps', () => {
    // Dev default when neither injected nor env provides metadata
    expect(resolveUiBuildInfo(undefined, {})).toEqual({
      version: '0.0.0.0.dev',
      baseVersion: '0.0.0',
      build: '0',
      commit: 'unknown',
      shortHash: 'dev',
      buildDate: 'unknown',
    });

    // Env-only fallback resolution with uppercase SHA normalization
    expect(
      resolveUiBuildInfo(undefined, {
        VITE_HUGO_VERSION: '0.1.0.184.9d6463c87',
        VITE_HUGO_BASE_VERSION: '0.1.0',
        VITE_HUGO_BUILD: '184',
        VITE_HUGO_COMMIT: '9D6463C87BA2689428E5228E939E458C44136826',
        VITE_HUGO_BUILD_DATE: '2026-10-27T14:00:00Z',
      }),
    ).toEqual({
      version: '0.1.0.184.9d6463c87',
      baseVersion: '0.1.0',
      build: '184',
      commit: '9d6463c87ba2689428e5228e939e458c44136826',
      shortHash: '9d6463c87',
      buildDate: '2026-10-27T14:00:00Z',
    });

    // Injected values take precedence over env values
    expect(
      resolveUiBuildInfo(
        {
          version: '1.2.3.55.abcdef123',
          baseVersion: '1.2.3',
          build: '55',
          commit: 'abcdef1234567890abcdef1234567890abcdef12',
          shortHash: 'abcdef123',
          buildDate: '2026-12-10T10:00:00Z',
        },
        {
          VITE_HUGO_VERSION: '0.1.0.1.000000000',
          VITE_HUGO_BASE_VERSION: '0.1.0',
          VITE_HUGO_BUILD: '1',
        },
      ),
    ).toEqual({
      version: '1.2.3.55.abcdef123',
      baseVersion: '1.2.3',
      build: '55',
      commit: 'abcdef1234567890abcdef1234567890abcdef12',
      shortHash: 'abcdef123',
      buildDate: '2026-12-10T10:00:00Z',
    });

    // 3-part stamp is composed into a 5-part string from parts
    expect(
      resolveUiBuildInfo(
        {
          version: '1.2.3',
          baseVersion: '1.2.3',
          build: '42',
          commit: '9d6463c87ba2689428e5228e939e458c44136826',
        },
        {},
      ),
    ).toEqual({
      version: '1.2.3.42.9d6463c87',
      baseVersion: '1.2.3',
      build: '42',
      commit: '9d6463c87ba2689428e5228e939e458c44136826',
      shortHash: '9d6463c87',
      buildDate: 'unknown',
    });

    // "dev" version string is composed from parts
    expect(
      resolveUiBuildInfo(
        { version: 'dev', baseVersion: '0.1.0', build: '7', commit: 'unknown' },
        {},
      ).version,
    ).toBe('0.1.0.7.dev');
  });

  it('AC3: Given /health loads with matching /healthz, health-row-hugo-web shows status UP and parity MATCH', async () => {
    const stubBuildInfo = {
      version: '0.1.0.184.9d6463c87',
      baseVersion: '0.1.0',
      build: '184',
      commit: '9d6463c87ba2689428e5228e939e458c44136826',
      shortHash: '9d6463c87',
      buildDate: '2026-10-27T14:00:00Z',
    };

    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof Request
            ? new URL(input.url).pathname
            : input.toString();
      if (url.startsWith('/api/v1/healthz')) {
        return new Response('Bad Gateway', { status: 502 });
      }
      if (url === '/healthz') {
        return new Response(
          JSON.stringify({
            status: 'ok',
            service: 'hugo-web',
            version: stubBuildInfo.version,
            baseVersion: stubBuildInfo.baseVersion,
            build: stubBuildInfo.build,
            hash: stubBuildInfo.commit,
            shortHash: stubBuildInfo.shortHash,
            commit: stubBuildInfo.commit,
            buildDate: stubBuildInfo.buildDate,
            buildTime: stubBuildInfo.buildDate,
            runtime: 'nginx/1.27.5',
            os: 'linux/amd64',
            hostname: 'hugo-web-1',
            startedAt: '2026-10-27T14:05:00Z',
            uptimeSec: '3665',
          }),
          {
            status: 200,
            headers: {
              'Content-Type': 'application/json',
              'X-Hugo-Version': stubBuildInfo.version,
              'X-Hugo-Commit': stubBuildInfo.shortHash,
              'Cache-Control': 'no-store',
            },
          },
        );
      }
      return new Response('Not Found', { status: 404 });
    });

    const history = createMemoryHistory({ initialEntries: ['/health'] });
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });

    render(createElement(App, { buildInfo: stubBuildInfo, history, queryClient }));

    const webRow = await screen.findByTestId('health-row-hugo-web');
    expect(within(webRow).getByText('UP')).toBeInTheDocument();
    expect(within(webRow).getByText('MATCH')).toBeInTheDocument();
    expect(within(webRow).getByText(stubBuildInfo.version)).toBeInTheDocument();
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${stubBuildInfo.version}`);
    expect(screen.getByTestId('system-health-unreachable')).toBeInTheDocument();
    expect(screen.queryByTestId('ui-version-update')).not.toBeInTheDocument();

    // Clicking refresh refetches fleet and web health
    const user = userEvent.setup();
    const callsBefore = fetchSpy.mock.calls.length;
    await user.click(screen.getByTestId('system-health-refresh'));
    await waitFor(() => {
      expect(fetchSpy.mock.calls.length).toBeGreaterThan(callsBefore);
    });
    expect(consoleErrorSpy).toHaveBeenCalled();

    // When /healthz reports a different version, parity shows DRIFT
    const drifted = mergeWebHealthIntoReport(
      unreachableFleetReport('FLEET_HTTP_502'),
      {
        info: {
          status: 'ok',
          service: 'hugo-web',
          version: '0.1.0.183.1a2b3c4d5',
          baseVersion: '0.1.0',
          build: '183',
          hash: '1a2b3c4d50000000000000000000000000000000',
          shortHash: '1a2b3c4d5',
          commit: '1a2b3c4d50000000000000000000000000000000',
          buildDate: '2026-10-27T13:00:00Z',
          runtime: 'nginx/1.27.5',
          os: 'linux/amd64',
          hostname: 'hugo-web-1',
          startedAt: '2026-10-27T13:05:00Z',
          uptimeSec: '60',
        },
        latencyMs: 2,
        headerVersion: '0.1.0.183.1a2b3c4d5',
        headerCommit: '1a2b3c4d5',
      },
      stubBuildInfo,
    );
    const driftedWeb = drifted.services.find((s) => s.service === 'hugo-web');
    expect(driftedWeb?.status).toBe('ok');
    expect(driftedWeb?.versionMatch).toBe(false);

    // When fleet gateway is reachable and has a newer version, footer shows reload prompt
    cleanup();
    const newerFleet: FleetReport = {
      status: 'ok',
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-10-27T15:00:00Z',
      version: '0.1.0.185.aaaaaaaaa',
      baseVersion: '0.1.0',
      build: '185',
      shortHash: 'aaaaaaaaa',
      allUp: true,
      allVersionMatch: true,
      totalServices: 1,
      upServices: 1,
      matchedServices: 1,
      services: [
        {
          service: 'hugo-web',
          program: 'Clients',
          module: 'WEB',
          kind: 'gateway',
          status: 'ok',
          version: '0.1.0.185.aaaaaaaaa',
          build: '185',
          shortHash: 'aaaaaaaaa',
          buildDate: '2026-10-27T14:55:00Z',
          go: 'nginx/1.27.5',
          uptimeSec: '120',
          latencyMs: 3,
          versionMatch: true,
        },
      ],
      runnerd: [],
    };
    const okClient: FleetHealthClient = {
      async GET() {
        return { data: newerFleet, response: new Response(JSON.stringify(newerFleet), { status: 200 }) };
      },
    };
    render(
      createElement(App, {
        buildInfo: stubBuildInfo,
        client: okClient,
        history: createMemoryHistory({ initialEntries: ['/health'] }),
        queryClient: new QueryClient({ defaultOptions: { queries: { retry: false } } }),
      }),
    );
    const fleetWebRow = await screen.findByTestId('health-row-hugo-web');
    expect(within(fleetWebRow).getByText('UP')).toBeInTheDocument();
    expect(within(fleetWebRow).getByText('MATCH')).toBeInTheDocument();
    expect(await screen.findByTestId('ui-version-update')).toHaveTextContent(
      'New version available — reload',
    );
  });

  it('AC4: Dockerfile, Compose fragment, Caddy route, and ready.d check enforce /healthz version headers and assert', () => {
    const dockerfile = readFileSync(join(REPO_ROOT, 'deploy/docker/web.Dockerfile'), 'utf8');
    expect(dockerfile).toContain('test "$(scripts/buildinfo.sh --version)" = "$VERSION"');
    expect(dockerfile).toContain('org.opencontainers.image.version');
    expect(dockerfile).toContain('org.opencontainers.image.revision');
    expect(dockerfile).toContain('org.opencontainers.image.created');

    const entrypoint = readFileSync(join(REPO_ROOT, 'deploy/docker/web-entrypoint.sh'), 'utf8');
    expect(entrypoint).toContain('X-Hugo-Version');
    expect(entrypoint).toContain('X-Hugo-Commit');
    expect(entrypoint).toContain('Cache-Control "no-store"');
    expect(entrypoint).toContain('location = /healthz');
    expect(entrypoint).toMatch(/try_files \\?\$uri \\?\$uri\/ \/index\.html;/);

    // AC3 (CR-052): /healthz disables nginx access_log noise without disabling root SPA logging.
    const healthzMatch = entrypoint.match(/location = \/healthz \{([\s\S]*?)\n {4}\}/);
    expect(healthzMatch).not.toBeNull();
    expect(healthzMatch?.[1]).toContain('access_log off;');
    const rootMatch = entrypoint.match(/location \/ \{([\s\S]*?)\n {4}\}/);
    expect(rootMatch).not.toBeNull();
    expect(rootMatch?.[1]).not.toContain('access_log off;');

    const composeFragment = readFileSync(
      join(REPO_ROOT, 'deploy/compose/services.d/web.yaml'),
      'utf8',
    );
    expect(composeFragment).toContain('hugo-web:');
    expect(composeFragment).toContain('deploy/docker/web.Dockerfile');
    expect(composeFragment).toContain('http://127.0.0.1:8080/healthz');

    const caddyFragment = readFileSync(
      join(REPO_ROOT, 'deploy/compose/routes.d/web.caddy'),
      'utf8',
    );
    expect(caddyFragment).toContain('handle /healthz');
    expect(caddyFragment).toContain('reverse_proxy hugo-web:8080');

    const readyCheck = readFileSync(join(REPO_ROOT, 'scripts/ready.d/10-web.sh'), 'utf8');
    expect(readyCheck).toContain('web-healthz');
    expect(readyCheck).toContain('X-Hugo-Version');
  });

  it('AC5: Vite define injects UI_BUILD_INFO matching scripts/buildinfo.sh, plus formatUptime and fetchFleetHealth helpers', async () => {
    const scriptVersion = execFileSync(join(REPO_ROOT, 'scripts/buildinfo.sh'), ['--version'], {
      cwd: REPO_ROOT,
      env: ambientBuildinfoEnv(),
      encoding: 'utf8',
    }).trim();

    expect(UI_BUILD_INFO.version).toBe(scriptVersion);
    expect(UI_BUILD_INFO.version.split('.')).toHaveLength(5);

    const webTarget = FLEET_TARGETS.find((t) => t.service === 'hugo-web');
    expect(webTarget).toEqual({
      service: 'hugo-web',
      program: 'Clients',
      module: 'WEB',
      kind: 'gateway',
      optional: false,
    });

    // formatUptime formatting
    expect(formatUptime(0)).toBe('0s');
    expect(formatUptime(5)).toBe('5s');
    expect(formatUptime(65)).toBe('1m 5s');
    expect(formatUptime(3665)).toBe('1h 1m 5s');
    expect(formatUptime(2 * 86_400 + 4 * 3_600 + 12 * 60 + 5)).toBe('2d 4h 12m 5s');
    expect(formatUptime('3600')).toBe('1h 0m 0s');
    expect(formatUptime(null)).toBe('—');
    expect(formatUptime(undefined)).toBe('—');
    expect(formatUptime(-1)).toBe('—');
    expect(formatUptime('not-a-number')).toBe('—');

    // isVersionMatch rules (parity by version or non-dev shortHash, never by "dev")
    expect(
      isVersionMatch(
        { version: '0.1.0.184.9d6463c87', shortHash: '9d6463c87' },
        '0.1.0.184.9d6463c87',
        '9d6463c87',
      ),
    ).toBe(true);
    expect(
      isVersionMatch(
        { version: '0.1.0.183.9d6463c87', shortHash: '9d6463c87' },
        '0.1.0.184.9d6463c87',
        '9d6463c87',
      ),
    ).toBe(true);
    expect(
      isVersionMatch(
        { version: '0.1.0.1.dev', shortHash: 'dev' },
        '0.1.0.2.dev',
        'dev',
      ),
    ).toBe(false);
    expect(
      isVersionMatch(
        { version: UNREACHABLE, shortHash: '9d6463c87' },
        '0.1.0.184.9d6463c87',
        '9d6463c87',
      ),
    ).toBe(false);

    // fetchFleetHealth fallback on HTTP error, invalid report, network error, and abort rethrow
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => {});

    const http503Client: FleetHealthClient = {
      async GET() {
        return { data: undefined, response: new Response('', { status: 503 }) };
      },
    };
    const r503 = await fetchFleetHealth(undefined, http503Client);
    expect(isUnreachable(r503)).toBe(true);
    expect(r503.status).toBe('down');
    expect(r503.totalServices).toBe(FLEET_TARGETS.length);
    expect(r503.services.every((s) => s.status === 'down' && s.message === 'FLEET_HTTP_503')).toBe(
      true,
    );

    const invalidClient: FleetHealthClient = {
      async GET() {
        return { data: {} as FleetReport, response: new Response('{}', { status: 200 }) };
      },
    };
    const rInvalid = await fetchFleetHealth(undefined, invalidClient);
    expect(rInvalid.services[0]?.message).toBe('FLEET_INVALID_REPORT');

    const netFailClient: FleetHealthClient = {
      async GET() {
        throw new TypeError('network down');
      },
    };
    const rNet = await fetchFleetHealth(undefined, netFailClient);
    expect(rNet.services[0]?.message).toBe('FLEET_UNREACHABLE');
    expect(errSpy).toHaveBeenCalledTimes(3);

    const controller = new AbortController();
    controller.abort();
    const abortClient: FleetHealthClient = {
      async GET() {
        throw new DOMException('Aborted', 'AbortError');
      },
    };
    await expect(fetchFleetHealth(controller.signal, abortClient)).rejects.toThrow();
  });
});
