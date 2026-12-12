export interface ExtensionBuildInfo {
  readonly version: string;
  readonly baseVersion: string;
  readonly build: string;
  readonly commit: string;
  readonly shortHash: string;
  readonly buildDate: string;
}

declare global {
  var __UI_BUILD_INFO__: Partial<ExtensionBuildInfo> | undefined;
  var __HUGO_BUILD_INFO__: Partial<ExtensionBuildInfo> | undefined;
}

const FIVE_PART_VERSION_RE = /^\d+\.\d+\.\d+\.\d+\.[0-9a-zA-Z]+$/;

export function resolveExtensionBuildInfo(
  injected?: Partial<ExtensionBuildInfo>,
): ExtensionBuildInfo {
  const source =
    injected ??
    globalThis.__UI_BUILD_INFO__ ??
    globalThis.__HUGO_BUILD_INFO__ ?? {
      version: import.meta.env.VITE_HUGO_VERSION,
      baseVersion: import.meta.env.VITE_HUGO_BASE_VERSION,
      build: import.meta.env.VITE_HUGO_BUILD,
      commit: import.meta.env.VITE_HUGO_COMMIT,
      shortHash: import.meta.env.VITE_HUGO_SHORT_HASH,
      buildDate: import.meta.env.VITE_HUGO_BUILD_DATE,
    };

  const baseVersion = (source.baseVersion ?? '').trim() || '0.0.0';
  const build = (source.build ?? '').trim() || '0';
  const commit = (source.commit ?? '').trim().toLowerCase() || 'unknown';
  const shortHash =
    (source.shortHash ?? '').trim() ||
    (commit !== 'unknown' ? commit.slice(0, 9) : 'dev');
  const buildDate = (source.buildDate ?? '').trim() || '';

  const rawVersion = (source.version ?? '').trim();
  const version = FIVE_PART_VERSION_RE.test(rawVersion)
    ? rawVersion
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
