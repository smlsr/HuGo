import react from '@vitejs/plugin-react';
import { defineConfig } from 'vitest/config';
import { resolveBuildInfo } from '../../tooling/buildinfo.mjs';

const info = resolveBuildInfo();

export default defineConfig({
  plugins: [react()],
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
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/core/test-setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
  },
});
