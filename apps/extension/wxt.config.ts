import { defineConfig, type UserManifest } from 'wxt';
import { resolveBuildInfo } from '../../tooling/buildinfo.mjs';
import { buildExtensionManifest } from './src/core/manifest.ts';

const info = resolveBuildInfo();
const manifest = buildExtensionManifest(info) as unknown as UserManifest;

export default defineConfig({
  modules: ['@wxt-dev/module-react'],
  manifestVersion: 3,
  manifest,
  vite: () => ({
    define: {
      'globalThis.__UI_BUILD_INFO__': JSON.stringify(info),
      'globalThis.__HUGO_BUILD_INFO__': JSON.stringify(info),
      'import.meta.env.VITE_HUGO_VERSION': JSON.stringify(info.version),
      'import.meta.env.VITE_HUGO_BASE_VERSION': JSON.stringify(info.baseVersion),
      'import.meta.env.VITE_HUGO_BUILD': JSON.stringify(info.build),
      'import.meta.env.VITE_HUGO_COMMIT': JSON.stringify(info.commit),
      'import.meta.env.VITE_HUGO_SHORT_HASH': JSON.stringify(info.shortHash),
      'import.meta.env.VITE_HUGO_BUILD_DATE': JSON.stringify(info.buildDate),
    },
  }),
});
