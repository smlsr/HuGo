import '@testing-library/jest-dom/vitest';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { cleanup, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { resolveBuildInfo } from '../../../../../../tooling/buildinfo.mjs';
import {
  EXTENSION_BUILD_INFO,
  formatExtensionDiagnostics,
  resolveExtensionBuildInfo,
} from '../buildinfo';
import { PopupVersionFooterMount } from '../../../popup/VersionFooterMount';
import { OptionsAboutMount } from '../../../options/AboutMount';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('CAP-UI-VERSION-FOOTER Browser Extension version surfaces', () => {
  it('TestAC3: renders tooling/buildinfo.mjs stamped version in popup footer and options About panel and copies diagnostics', async () => {
    const user = userEvent.setup();
    const stamped = resolveBuildInfo();
    const resolved = resolveExtensionBuildInfo(stamped);

    // Build-time define injection via tooling/buildinfo.mjs stamps EXTENSION_BUILD_INFO directly.
    expect(EXTENSION_BUILD_INFO.version).toBe(stamped.version);
    expect(EXTENSION_BUILD_INFO.shortHash).toBe(stamped.shortHash);
    expect(resolved.version).toBe(stamped.version);
    expect(resolved.shortHash).toBe(stamped.shortHash);
    expect(resolved.version.split('.')).toHaveLength(5);

    const onOpenOptions = vi.fn();
    const writeText = vi.fn(async (_text: string) => {});
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    render(
      <div>
        <PopupVersionFooterMount buildInfo={resolved} onOpenOptions={onOpenOptions} />
        <OptionsAboutMount buildInfo={resolved} />
      </div>,
    );

    const footer = screen.getByTestId('ext-version-footer');
    expect(footer).toHaveTextContent(`v${stamped.version}`);

    await user.click(screen.getByTestId('ext-open-about'));
    expect(onOpenOptions).toHaveBeenCalledTimes(1);

    const aboutVersion = screen.getByTestId('ext-about-version');
    expect(aboutVersion).toHaveTextContent(`v${stamped.version}`);
    expect(screen.getByText(`#${stamped.build}`)).toBeInTheDocument();
    expect(screen.getByText(stamped.shortHash)).toBeInTheDocument();

    const copyBtn = screen.getByTestId('ext-version-copy');
    await user.click(copyBtn);
    expect(writeText).toHaveBeenCalledWith(formatExtensionDiagnostics(resolved));
    expect(copyBtn).toHaveTextContent('Copied');
  });

  it('TestAC3_ZeroHardcodedVersions: extension version-about sources contain zero hardcoded 5-part version literals', () => {
    const here = path.dirname(fileURLToPath(import.meta.url));
    const extSrcRoot = path.resolve(here, '../../..');
    const hardcoded = /['"]v?\d+\.\d+\.\d+\.\d+\.[0-9a-f]{7,}['"]/;

    const walk = (dir: string): string[] => {
      const entries = fs.readdirSync(dir, { withFileTypes: true });
      const files: string[] = [];
      for (const entry of entries) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) {
          if (entry.name === '__tests__') continue;
          files.push(...walk(full));
        } else if (entry.name.endsWith('.ts') || entry.name.endsWith('.tsx')) {
          files.push(full);
        }
      }
      return files;
    };

    const sourceFiles = walk(extSrcRoot);
    expect(sourceFiles.length).toBeGreaterThanOrEqual(4);
    for (const file of sourceFiles) {
      const content = fs.readFileSync(file, 'utf8');
      expect(hardcoded.test(content), `${file} must not hardcode a version literal`).toBe(false);
    }
  });

  it('TestAC3_SlowClientsBuildScript: apps/extension package defines filter name and build script targeting .output', () => {
    const here = path.dirname(fileURLToPath(import.meta.url));
    const extRoot = path.resolve(here, '../../../..');
    const pkg = JSON.parse(
      fs.readFileSync(path.join(extRoot, 'package.json'), 'utf8'),
    ) as { name?: string; scripts?: Record<string, string> };
    expect(pkg.name).toBe('extension');
    expect(pkg.scripts?.build).toBeTruthy();

    const viteConfig = fs.readFileSync(path.join(extRoot, 'vite.config.ts'), 'utf8');
    expect(viteConfig).toContain("outDir: '.output'");
  });
});
