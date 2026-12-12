import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { inflateSync } from 'node:zlib';
import { createElement } from 'react';
import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient } from '@tanstack/react-query';
import { cleanup, render, screen } from '@testing-library/react';
import { build as viteBuild } from 'vite';
import { afterEach, describe, expect, it } from 'vitest';
import { App } from '../App';

const REPO_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../../..');
const BRAND_DIR = join(REPO_ROOT, 'assets/brand');
const ICONS_DIR = join(BRAND_DIR, 'icons');
const WEB_PUBLIC_DIR = join(REPO_ROOT, 'apps/web/public');

const PNG_SIGNATURE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function readPngHeader(filePath: string): { width: number; height: number; colorType: number } {
  const buf = readFileSync(filePath);
  expect(buf.subarray(0, 8).equals(PNG_SIGNATURE)).toBe(true);
  expect(buf.subarray(12, 16).toString('ascii')).toBe('IHDR');
  return {
    width: buf.readUInt32BE(16),
    height: buf.readUInt32BE(20),
    colorType: buf.readUInt8(25),
  };
}

function readIcoSizes(filePath: string): number[] {
  const buf = readFileSync(filePath);
  expect(buf.readUInt16LE(0)).toBe(0);
  expect(buf.readUInt16LE(2)).toBe(1);
  const count = buf.readUInt16LE(4);
  const sizes: number[] = [];
  for (let i = 0; i < count; i += 1) {
    const offset = 6 + i * 16;
    const width = buf.readUInt8(offset) || 256;
    const height = buf.readUInt8(offset + 1) || 256;
    expect(width).toBe(height);
    sizes.push(width);
  }
  return sizes.sort((a, b) => a - b);
}

function paethPredictor(a: number, b: number, c: number): number {
  const p = a + b - c;
  const pa = Math.abs(p - a);
  const pb = Math.abs(p - b);
  const pc = Math.abs(p - c);
  if (pa <= pb && pa <= pc) return a;
  if (pb <= pc) return b;
  return c;
}

function decodeRgbaPng(filePath: string): { width: number; height: number; pixels: Uint8Array } {
  const buf = readFileSync(filePath);
  const hdr = readPngHeader(filePath);
  expect(hdr.colorType).toBe(6);
  const idatChunks: Buffer[] = [];
  let offset = 8;
  while (offset < buf.length) {
    const length = buf.readUInt32BE(offset);
    const type = buf.subarray(offset + 4, offset + 8).toString('ascii');
    if (type === 'IDAT') {
      idatChunks.push(buf.subarray(offset + 8, offset + 8 + length));
    }
    offset += 12 + length;
    if (type === 'IEND') break;
  }
  const raw = inflateSync(Buffer.concat(idatChunks));
  const bpp = 4;
  const stride = hdr.width * bpp;
  const pixels = new Uint8Array(hdr.height * stride);
  for (let y = 0; y < hdr.height; y += 1) {
    const rowStart = y * (stride + 1);
    const filter = raw[rowStart];
    const outRow = y * stride;
    for (let i = 0; i < stride; i += 1) {
      const x = raw[rowStart + 1 + i];
      const a = i >= bpp ? pixels[outRow + i - bpp] : 0;
      const b = y > 0 ? pixels[outRow - stride + i] : 0;
      const c = y > 0 && i >= bpp ? pixels[outRow - stride + i - bpp] : 0;
      let val = x;
      if (filter === 1) val = (x + a) & 0xff;
      else if (filter === 2) val = (x + b) & 0xff;
      else if (filter === 3) val = (x + ((a + b) >> 1)) & 0xff;
      else if (filter === 4) val = (x + paethPredictor(a, b, c)) & 0xff;
      pixels[outRow + i] = val;
    }
  }
  return { width: hdr.width, height: hdr.height, pixels };
}

afterEach(() => {
  cleanup();
});

describe('CR-006 HuGo brand artwork, SVGs, and multi-platform icon kit', () => {
  it('AC1: Canonical assets/brand/ masters, RGBA cutouts, vector SVGs, and multi-platform icons exist with valid geometry', () => {
    // Optimized JPEG masters
    for (const jpg of ['hugo-icon-dark-gradient.jpg', 'hugo-lockup-dark-gradient.jpg']) {
      const buf = readFileSync(join(BRAND_DIR, jpg));
      expect(buf.readUInt16BE(0)).toBe(0xffd8);
      expect(buf.length).toBeGreaterThan(10_000);
    }

    // Lossless RGBA master and true-alpha transparent cutouts (PNG colorType 6 = RGBA)
    const rgbaAssets: Array<[string, number, number]> = [
      ['hugo-mark.png', 2048, 2048],
      ['hugo-mark-transparent.png', 1024, 1024],
      ['hugo-lockup-light.png', 2050, 728],
      ['hugo-lockup-dark.png', 2050, 728],
    ];
    for (const [name, width, height] of rgbaAssets) {
      const hdr = readPngHeader(join(BRAND_DIR, name));
      expect(hdr).toEqual({ width, height, colorType: 6 });
    }

    // Faithful SVG vector equivalents
    const svgs: Array<[string, string]> = [
      ['hugo-mark.svg', '0 0 512 512'],
      ['hugo-icon.svg', '0 0 512 512'],
      ['hugo-lockup-light.svg', '0 0 1025 364'],
      ['hugo-lockup-dark.svg', '0 0 1025 364'],
    ];
    for (const [name, viewBox] of svgs) {
      const svg = readFileSync(join(BRAND_DIR, name), 'utf8');
      expect(svg).toContain('<svg xmlns="http://www.w3.org/2000/svg"');
      expect(svg).toContain(`viewBox="${viewBox}"`);
      expect(svg).toContain('</svg>');
    }

    // Multi-platform icons bundle
    expect(readIcoSizes(join(ICONS_DIR, 'favicon.ico'))).toEqual([16, 32, 48]);
    const iconPngs: Array<[string, number]> = [
      ['favicon-16x16.png', 16],
      ['favicon-32x32.png', 32],
      ['apple-touch-icon.png', 180],
      ['icon-192.png', 192],
      ['icon-512.png', 512],
      ['icon-maskable-512.png', 512],
      ['icon-1024.png', 1024],
    ];
    for (const [name, size] of iconPngs) {
      const hdr = readPngHeader(join(ICONS_DIR, name));
      expect(hdr.width).toBe(size);
      expect(hdr.height).toBe(size);
    }

    const brandReadme = readFileSync(join(BRAND_DIR, 'README.md'), 'utf8');
    expect(brandReadme).toContain('#00DFC4');
    expect(brandReadme).toContain('#00C85E');
    expect(brandReadme).toContain('#2357F6');
    expect(brandReadme).toContain('icon-maskable-512.png');
  });

  it('AC2: apps/web/index.html and manifest.webmanifest wire canonical favicons, PWA icons, and theme color with byte parity', () => {
    const html = readFileSync(join(REPO_ROOT, 'apps/web/index.html'), 'utf8');
    expect(html).toContain('href="/favicon.ico"');
    expect(html).toContain('href="/hugo-mark.svg"');
    expect(html).toContain('href="/favicon-32x32.png"');
    expect(html).toContain('href="/favicon-16x16.png"');
    expect(html).toContain('href="/apple-touch-icon.png"');
    expect(html).toContain('href="/manifest.webmanifest"');
    expect(html).toContain('name="theme-color" content="#0A1628"');

    const manifest = JSON.parse(
      readFileSync(join(WEB_PUBLIC_DIR, 'manifest.webmanifest'), 'utf8'),
    ) as {
      name: string;
      short_name: string;
      theme_color: string;
      background_color: string;
      icons: Array<{ src: string; sizes: string; type: string; purpose?: string }>;
    };

    expect(manifest.short_name).toBe('HuGo');
    expect(manifest.theme_color).toBe('#0A1628');
    expect(manifest.background_color).toBe('#0A1628');
    expect(manifest.icons.some((i) => i.src === '/icon-192.png' && i.sizes === '192x192')).toBe(
      true,
    );
    expect(manifest.icons.some((i) => i.src === '/icon-512.png' && i.sizes === '512x512')).toBe(
      true,
    );
    expect(
      manifest.icons.some(
        (i) => i.src === '/icon-maskable-512.png' && i.purpose === 'maskable',
      ),
    ).toBe(true);

    const syncedFiles: Array<[string, string]> = [
      ['icons/favicon.ico', 'favicon.ico'],
      ['icons/favicon-16x16.png', 'favicon-16x16.png'],
      ['icons/favicon-32x32.png', 'favicon-32x32.png'],
      ['icons/apple-touch-icon.png', 'apple-touch-icon.png'],
      ['icons/icon-192.png', 'icon-192.png'],
      ['icons/icon-512.png', 'icon-512.png'],
      ['icons/icon-maskable-512.png', 'icon-maskable-512.png'],
      ['hugo-mark.svg', 'hugo-mark.svg'],
      ['hugo-icon.svg', 'hugo-icon.svg'],
      ['hugo-lockup-dark.svg', 'hugo-lockup-dark.svg'],
      ['hugo-lockup-light.svg', 'hugo-lockup-light.svg'],
    ];
    for (const [brandRel, publicRel] of syncedFiles) {
      const a = readFileSync(join(BRAND_DIR, brandRel));
      const b = readFileSync(join(WEB_PUBLIC_DIR, publicRel));
      expect(a.equals(b), `${publicRel} must match assets/brand/${brandRel}`).toBe(true);
    }
  });

  it('AC3: Vite build bundles public brand icons and manifest into dist/ and web.Dockerfile copies apps/web/public', async () => {
    const dockerfile = readFileSync(join(REPO_ROOT, 'deploy/docker/web.Dockerfile'), 'utf8');
    expect(dockerfile).toContain('COPY apps/web/public ./apps/web/public');

    const rootReadme = readFileSync(join(REPO_ROOT, 'README.md'), 'utf8');
    expect(rootReadme).toContain('assets/brand/hugo-lockup-dark.svg');
    expect(rootReadme).toContain('assets/brand/hugo-lockup-light.svg');

    const outDir = mkdtempSync(join(tmpdir(), 'hugo-web-brand-'));
    try {
      await viteBuild({
        root: join(REPO_ROOT, 'apps/web'),
        configFile: join(REPO_ROOT, 'apps/web/vite.config.ts'),
        logLevel: 'silent',
        build: {
          outDir,
          emptyOutDir: true,
        },
      });
      for (const rel of [
        'favicon.ico',
        'favicon-16x16.png',
        'favicon-32x32.png',
        'apple-touch-icon.png',
        'icon-192.png',
        'icon-512.png',
        'icon-maskable-512.png',
        'hugo-mark.svg',
        'hugo-lockup-dark.svg',
        'manifest.webmanifest',
      ]) {
        expect(existsSync(join(outDir, rel)), `dist/${rel} should exist`).toBe(true);
      }
    } finally {
      rmSync(outDir, { recursive: true, force: true });
    }
  }, 30_000);

  it('AC4: Home page renders the official HuGo brand lockup with accessible alt text and keeps ui-version', async () => {
    const stubBuildInfo = {
      version: '0.1.0.184.9d6463c87',
      baseVersion: '0.1.0',
      build: '184',
      commit: '9d6463c87ba2689428e5228e939e458c44136826',
      shortHash: '9d6463c87',
      buildDate: '2026-10-27T14:00:00Z',
    };
    const noopClient = {
      async GET() {
        return { data: undefined, response: new Response('', { status: 503 }) };
      },
    };
    render(
      createElement(App, {
        buildInfo: stubBuildInfo,
        client: noopClient,
        history: createMemoryHistory({ initialEntries: ['/'] }),
        queryClient: new QueryClient({ defaultOptions: { queries: { retry: false } } }),
      }),
    );

    const logo = await screen.findByTestId('brand-lockup');
    expect(logo).toHaveAttribute('src', '/hugo-lockup-dark.svg');
    expect(logo).toHaveAttribute('alt', 'HuGo');
    expect(screen.getByTestId('ui-version')).toHaveTextContent(`v${stubBuildInfo.version}`);
  });

  it('AC5: CR-011 removes legacy Humanify branding from lockup SVGs, lockup PNGs, web metadata, and docs', () => {
    const textFiles = [
      join(BRAND_DIR, 'hugo-lockup-dark.svg'),
      join(BRAND_DIR, 'hugo-lockup-light.svg'),
      join(WEB_PUBLIC_DIR, 'hugo-lockup-dark.svg'),
      join(WEB_PUBLIC_DIR, 'hugo-lockup-light.svg'),
      join(BRAND_DIR, 'README.md'),
      join(REPO_ROOT, 'README.md'),
      join(REPO_ROOT, 'apps/web/index.html'),
      join(WEB_PUBLIC_DIR, 'manifest.webmanifest'),
    ];
    for (const filePath of textFiles) {
      const content = readFileSync(filePath, 'utf8');
      expect(content.toLowerCase(), `${filePath} must not reference Humanify`).not.toContain(
        'humanify',
      );
    }

    const manifest = JSON.parse(
      readFileSync(join(WEB_PUBLIC_DIR, 'manifest.webmanifest'), 'utf8'),
    ) as { name: string; short_name: string };
    expect(manifest.name).toBe('HuGo');
    expect(manifest.short_name).toBe('HuGo');

    for (const [name, groupId] of [
      ['hugo-lockup-dark.svg', 'hd-wordmark'],
      ['hugo-lockup-light.svg', 'hl-wordmark'],
    ] as const) {
      const svg = readFileSync(join(BRAND_DIR, name), 'utf8');
      expect(svg).toContain('aria-label="HuGo"');
      const groupMatch = svg.match(new RegExp(`<g id="${groupId}"[^>]*>([\\s\\S]*?)</g>`));
      expect(groupMatch, `${name} should contain #${groupId}`).not.toBeNull();
      const paths = groupMatch![1].match(/<path\b/g) ?? [];
      expect(paths.length, `${name} #${groupId} must contain only the hugo wordmark path`).toBe(1);
    }

    // Both transparent lockup PNGs must have zero non-transparent pixels in the former subtitle box.
    for (const name of ['hugo-lockup-dark.png', 'hugo-lockup-light.png']) {
      const { width, pixels } = decodeRgbaPng(join(BRAND_DIR, name));
      let nonTransparent = 0;
      for (let y = 550; y <= 680; y += 1) {
        for (let x = 780; x <= 1370; x += 1) {
          if (pixels[(y * width + x) * 4 + 3] > 0) {
            nonTransparent += 1;
          }
        }
      }
      expect(nonTransparent, `${name} must have no pixels in former subtitle region`).toBe(0);
    }
  });
});
