export interface ExtensionBuildInfo {
  readonly version: string;
  readonly baseVersion: string;
  readonly build: string;
  readonly commit: string;
  readonly shortHash: string;
  readonly buildDate: string;
}

declare global {
  var __HUGO_BUILD_INFO__: Partial<ExtensionBuildInfo> | undefined;
  var __UI_BUILD_INFO__: Partial<ExtensionBuildInfo> | undefined;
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

export function resolveExtensionBuildInfo(
  injected?: Partial<ExtensionBuildInfo>,
  env?: BuildEnv,
): ExtensionBuildInfo {
  const metaEnv: BuildEnv =
    env ?? ((import.meta as unknown as { env?: BuildEnv }).env ?? {});
  const source =
    injected ?? globalThis.__HUGO_BUILD_INFO__ ?? globalThis.__UI_BUILD_INFO__;

  const pick = (key: keyof ExtensionBuildInfo, envKey: string) =>
    nonEmpty(source?.[key]) ?? nonEmpty(metaEnv[envKey]);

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

  return {
    version,
    baseVersion,
    build,
    commit,
    shortHash,
    buildDate,
  };
}

export const EXTENSION_BUILD_INFO: ExtensionBuildInfo = resolveExtensionBuildInfo();

export function formatExtensionDiagnostics(
  info: ExtensionBuildInfo = EXTENSION_BUILD_INFO,
): string {
  return [
    `HuGo Browser Extension v${info.version}`,
    `Build: #${info.build}`,
    `Commit: ${info.shortHash}`,
    `Built: ${info.buildDate}`,
  ].join(' | ');
}
