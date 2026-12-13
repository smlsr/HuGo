/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_HUGO_VERSION?: string;
  readonly VITE_HUGO_BASE_VERSION?: string;
  readonly VITE_HUGO_BUILD?: string;
  readonly VITE_HUGO_COMMIT?: string;
  readonly VITE_HUGO_SHORT_HASH?: string;
  readonly VITE_HUGO_BUILD_DATE?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

declare module '*tooling/buildinfo.mjs' {
  export interface ResolvedBuildInfo {
    version: string;
    baseVersion: string;
    build: string;
    commit: string;
    shortHash: string;
    buildDate: string;
  }

  export function resolveBuildInfo(env?: NodeJS.ProcessEnv): ResolvedBuildInfo;
  export function render(info: ResolvedBuildInfo, mode: string, file?: string): string;
}
