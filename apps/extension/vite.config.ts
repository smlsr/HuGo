import path from 'node:path';
import { fileURLToPath } from 'node:url';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';
import { resolveBuildInfo } from '../../tooling/buildinfo.mjs';

const info = resolveBuildInfo();
const rootDir = path.dirname(fileURLToPath(import.meta.url));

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
  build: {
    outDir: '.output',
    emptyOutDir: true,
    lib: {
      entry: {
        index: path.resolve(rootDir, 'src/components/version-about/index.ts'),
        popup: path.resolve(rootDir, 'src/popup/VersionFooterMount.tsx'),
        options: path.resolve(rootDir, 'src/options/AboutMount.tsx'),
      },
      formats: ['es'],
    },
    rollupOptions: {
      external: ['react', 'react-dom', 'react/jsx-runtime'],
    },
  },
});
