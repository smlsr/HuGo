/**
 * Build info resolution, fleet target registry, and health probing for HUGO Web
 * (docs/spec/VERSIONING.md §V2.3, §V4, §V8.7).
 *
 * Transitional structural types below match `api/openapi/hugo.v1.yaml`
 * (`HealthInfo`, `FleetServiceRow`, `FleetReport`) until `CON-CODEGEN` delivers
 * `@hugo/api-client-ts`.
 */

export interface UiBuildInfo {
  version: string;
  baseVersion: string;
  build: string;
  commit: string;
  shortHash: string;
  buildDate: string;
}

export interface HealthInfo {
  status: string;
  service: string;
  version: string;
  baseVersion: string;
  build: string;
  hash: string;
  shortHash: string;
  commit: string;
  buildDate: string;
  buildTime?: string;
  runtime: string;
  os: string;
  hostname: string;
  startedAt: string;
  uptimeSec: string;
}

export interface FleetServiceRow {
  service: string;
  program: string;
  module: string;
  kind: string;
  status: string;
  version: string;
  baseVersion?: string;
  build?: string;
  hash?: string;
  shortHash?: string;
  buildDate?: string;
  go?: string;
  startedAt?: string;
  uptimeSec?: string;
  message?: string;
  latencyMs?: number;
  versionMatch: boolean;
}

export interface FleetReport {
  status: string;
  service: string;
  mode: string;
  checkedAt: string;
  version: string;
  baseVersion?: string;
  build?: string;
  hash?: string;
  shortHash?: string;
  buildDate?: string;
  go?: string;
  startedAt?: string;
  uptimeSec?: string;
  schemaVersion?: string;
  skillsBundleVersion?: string;
  allUp: boolean;
  allVersionMatch: boolean;
  totalServices: number;
  upServices: number;
  matchedServices: number;
  services: FleetServiceRow[];
  runnerd: FleetServiceRow[];
}

export interface FleetHealthClient {
  GET(
    path: '/api/v1/healthz',
    options: { params: { query: { all: boolean } }; signal?: AbortSignal },
  ): Promise<{ data?: FleetReport; response: Response }>;
}

export interface WebHealthProbe {
  info: HealthInfo;
  latencyMs: number;
  headerVersion: string | null;
  headerCommit: string | null;
}

declare global {
  var __UI_BUILD_INFO__: Partial<UiBuildInfo> | undefined;
  var __HUGO_BUILD_INFO__: Partial<UiBuildInfo> | undefined;
}

type BuildEnv = Partial<Record<string, string | boolean | undefined>>;

const nonEmpty = (v: unknown): string | undefined => {
  if (typeof v !== 'string') return undefined;
  const trimmed = v.trim();
  if (trimmed === '' || trimmed.toLowerCase() === 'unknown') return undefined;
  return trimmed;
};

const isFivePartVersion = (v: string): boolean => {
  const parts = v.split('.');
  return parts.length === 5 && parts.every((part) => part.length > 0);
};

export function resolveUiBuildInfo(
  injected: Partial<UiBuildInfo> | undefined,
  env: BuildEnv,
): UiBuildInfo {
  const pick = (key: keyof UiBuildInfo, envKey: string) =>
    nonEmpty(injected?.[key]) ?? nonEmpty(env[envKey]);

  const baseVersion = pick('baseVersion', 'VITE_HUGO_BASE_VERSION') ?? '0.0.0';
  const build = pick('build', 'VITE_HUGO_BUILD') ?? '0';
  const rawCommit = pick('commit', 'VITE_HUGO_COMMIT');
  const commit = rawCommit ? rawCommit.toLowerCase() : 'unknown';
  const rawShortHash = pick('shortHash', 'VITE_HUGO_SHORT_HASH');
  const shortHash = rawShortHash
    ? rawShortHash.toLowerCase()
    : commit === 'unknown'
      ? 'dev'
      : commit.slice(0, 9);
  const buildDate = pick('buildDate', 'VITE_HUGO_BUILD_DATE') ?? 'unknown';
  const stamped = pick('version', 'VITE_HUGO_VERSION');
  const version =
    stamped && isFivePartVersion(stamped)
      ? stamped
      : `${baseVersion}.${build}.${shortHash}`;

  return { version, baseVersion, build, commit, shortHash, buildDate };
}

export const UI_BUILD_INFO: UiBuildInfo = resolveUiBuildInfo(
  globalThis.__UI_BUILD_INFO__ ?? globalThis.__HUGO_BUILD_INFO__,
  import.meta.env,
);

export function formatUptime(seconds: number | string | null | undefined): string {
  const total = typeof seconds === 'string' && seconds.trim() !== '' ? Number(seconds) : seconds;
  if (typeof total !== 'number' || !Number.isFinite(total) || total < 0) return '—';
  let rest = Math.floor(total);
  const parts: string[] = [];
  for (const [unit, size] of [
    ['d', 86_400],
    ['h', 3_600],
    ['m', 60],
  ] as const) {
    const n = Math.floor(rest / size);
    rest -= n * size;
    if (n > 0 || parts.length > 0) parts.push(`${n}${unit}`);
  }
  parts.push(`${rest}s`);
  return parts.join(' ');
}

export const FLEET_TARGETS = [
  { service: 'hugo-cloud-api', program: 'Platform', module: 'API', kind: 'gateway', optional: false },
  { service: 'hugo-cloud-hub', program: 'Platform', module: 'TUNNEL', kind: 'worker', optional: false },
  { service: 'hugo-cloud-scheduler', program: 'Platform', module: 'SCHEDULER', kind: 'worker', optional: false },
  { service: 'hugo-cloud-worker', program: 'Platform', module: 'WORKER', kind: 'worker', optional: false },
  { service: 'hugo-web', program: 'Clients', module: 'WEB', kind: 'gateway', optional: false },
  { service: 'hugo-bifrost', program: 'AI', module: 'GATEWAY', kind: 'engine', optional: false },
  { service: 'hugo-otel-collector', program: 'Platform', module: 'TELEMETRY', kind: 'worker', optional: true },
  { service: 'hugo-fakes', program: 'Test', module: 'FAKES', kind: 'worker', optional: true },
  { service: 'computer-image', program: 'Content', module: 'COMPUTER', kind: 'corpus', optional: false },
  { service: 'plugins-bundle', program: 'Content', module: 'PLUGINS', kind: 'corpus', optional: true },
] as const;

export const UNREACHABLE = 'unreachable';
export const FLEET_HEALTH_QUERY_KEY = ['health', 'fleet'] as const;
export const WEB_HEALTH_QUERY_KEY = ['health', 'web'] as const;
export const FLEET_CHECK_INTERVAL_MS = 5 * 60 * 1000;

export function isVersionMatch(
  row: { version?: string; shortHash?: string },
  refVer: string,
  refShort: string,
): boolean {
  if (!row.version || row.version === UNREACHABLE) {
    return false;
  }
  if (row.version === refVer) {
    return true;
  }
  return (
    Boolean(row.shortHash) &&
    row.shortHash !== '—' &&
    row.shortHash !== 'dev' &&
    row.shortHash === refShort
  );
}

export function unreachableFleetReport(
  message: string,
  checkedAt = new Date().toISOString(),
): FleetReport {
  return {
    status: 'down',
    service: 'hugo-cloud-api',
    mode: 'live',
    checkedAt: checkedAt.replace(/\.\d+Z$/, 'Z'),
    version: UNREACHABLE,
    allUp: false,
    allVersionMatch: false,
    totalServices: FLEET_TARGETS.length,
    upServices: 0,
    matchedServices: 0,
    services: FLEET_TARGETS.map(({ service, program, module, kind }) => ({
      service,
      program,
      module,
      kind,
      status: 'down',
      version: UNREACHABLE,
      versionMatch: false,
      message,
    })),
    runnerd: [],
  };
}

export const isUnreachable = (report: FleetReport): boolean => report.version === UNREACHABLE;

function createDefaultFleetClient(): FleetHealthClient {
  return {
    async GET(path, options) {
      const qs = options.params.query.all ? '?all=true' : '';
      const response = await fetch(`${path}${qs}`, {
        method: 'GET',
        headers: { Accept: 'application/json' },
        signal: options.signal,
      });
      let data: FleetReport | undefined;
      if (response.status === 200) {
        try {
          data = (await response.json()) as FleetReport;
        } catch {
          data = undefined;
        }
      }
      return { data, response };
    },
  };
}

/** Never rejects except on abort, so callers always get a report. */
export async function fetchFleetHealth(
  signal?: AbortSignal,
  client: FleetHealthClient = createDefaultFleetClient(),
): Promise<FleetReport> {
  let code: string;
  try {
    const { data, response } = await client.GET('/api/v1/healthz', {
      params: { query: { all: true } },
      signal,
    });
    if (response.status === 200 && data && Array.isArray(data.services)) {
      return data;
    }
    code = response.status === 200 ? 'FLEET_INVALID_REPORT' : `FLEET_HTTP_${response.status}`;
  } catch (err) {
    if (signal?.aborted) throw err;
    code = 'FLEET_UNREACHABLE';
  }
  console.error(
    JSON.stringify({
      severity: 'ERROR',
      message: 'fleet.error',
      code,
      version: UI_BUILD_INFO.version,
      commit: UI_BUILD_INFO.shortHash,
    }),
  );
  return unreachableFleetReport(code);
}

/** Probes `hugo-web`'s own `/healthz` shim so `/health` can report live web status and parity even before `hugo-cloud-api` is up. */
export async function fetchWebHealth(signal?: AbortSignal): Promise<WebHealthProbe | null> {
  const started = performance.now();
  try {
    const response = await fetch('/healthz', {
      method: 'GET',
      headers: { Accept: 'application/json' },
      signal,
    });
    const latencyMs = Math.max(0, Math.round(performance.now() - started));
    if (response.status !== 200) return null;
    const info = (await response.json()) as Partial<HealthInfo>;
    if (
      typeof info !== 'object' ||
      info === null ||
      typeof info.service !== 'string' ||
      typeof info.status !== 'string' ||
      typeof info.version !== 'string'
    ) {
      return null;
    }
    return {
      info: {
        status: info.status,
        service: info.service,
        version: info.version,
        baseVersion: info.baseVersion ?? '0.0.0',
        build: info.build ?? '0',
        hash: info.hash ?? info.commit ?? 'unknown',
        shortHash: info.shortHash ?? 'dev',
        commit: info.commit ?? info.hash ?? 'unknown',
        buildDate: info.buildDate ?? info.buildTime ?? 'unknown',
        buildTime: info.buildTime ?? info.buildDate,
        runtime: info.runtime ?? 'nginx',
        os: info.os ?? 'linux',
        hostname: info.hostname ?? 'unknown',
        startedAt: info.startedAt ?? 'unknown',
        uptimeSec: info.uptimeSec ?? '0',
      },
      latencyMs,
      headerVersion: response.headers.get('X-Hugo-Version'),
      headerCommit: response.headers.get('X-Hugo-Commit'),
    };
  } catch (err) {
    if (signal?.aborted) throw err;
    return null;
  }
}

function isServiceUp(status: string): boolean {
  const normalized = status.toLowerCase();
  return normalized === 'ok' || normalized === 'up' || normalized === 'ready';
}

/**
 * When the fleet gateway is unreachable (e.g. before `hugo-cloud-api` is deployed),
 * updates the `hugo-web` row from its own `/healthz` response and checks parity
 * against the UI bundle's build info.
 */
export function mergeWebHealthIntoReport(
  report: FleetReport,
  probe: WebHealthProbe | null,
  buildInfo: UiBuildInfo = UI_BUILD_INFO,
): FleetReport {
  if (!isUnreachable(report) || !probe || probe.info.service !== 'hugo-web') {
    return report;
  }
  const { info, latencyMs } = probe;
  const matched =
    isServiceUp(info.status) &&
    isVersionMatch(
      { version: info.version, shortHash: info.shortHash },
      buildInfo.version,
      buildInfo.shortHash,
    );

  const services = report.services.map((row) => {
    if (row.service !== 'hugo-web') return row;
    return {
      ...row,
      status: info.status,
      version: info.version,
      baseVersion: info.baseVersion,
      build: info.build,
      hash: info.hash,
      shortHash: info.shortHash,
      buildDate: info.buildDate,
      go: info.runtime,
      startedAt: info.startedAt,
      uptimeSec: info.uptimeSec,
      latencyMs,
      versionMatch: matched,
      message: undefined,
    };
  });

  const upServices = services.filter((row) => isServiceUp(row.status)).length;
  const matchedServices = services.filter((row) => row.versionMatch).length;

  return {
    ...report,
    upServices,
    matchedServices,
    services,
  };
}
