import { describe, expect, it } from 'vitest';
import { resolveBuildInfo } from '../../../../../tooling/buildinfo.mjs';
import {
  EXTENSION_BUILD_INFO,
  EXTENSION_OPTIONAL_HOST_PERMISSIONS,
  EXTENSION_OPTIONAL_PERMISSIONS,
  EXTENSION_PERMISSIONS,
  buildExtensionManifest,
  formatManifestNumericVersion,
  resolveExtensionBuildInfo,
} from '../index.ts';

describe('EXT-SHELL manifest and versioning', () => {
  it('AC4: manifest declares MV3 permissions, optional permissions, optional host permissions, and buildinfo version', () => {
    const info = resolveBuildInfo();
    const manifest = buildExtensionManifest(info);

    expect(manifest.permissions).toEqual([
      'activeTab',
      'sidePanel',
      'contextMenus',
      'scripting',
      'nativeMessaging',
      'identity',
      'storage',
    ]);
    expect(manifest.permissions).toEqual([...EXTENSION_PERMISSIONS]);
    expect(manifest.optional_permissions).toEqual(['cookies', 'debugger']);
    expect(manifest.optional_permissions).toEqual([
      ...EXTENSION_OPTIONAL_PERMISSIONS,
    ]);
    expect(manifest.optional_host_permissions).toEqual([
      'https://*/*',
      'http://*/*',
    ]);
    expect(manifest.optional_host_permissions).toEqual([
      ...EXTENSION_OPTIONAL_HOST_PERMISSIONS,
    ]);

    expect(manifest.version_name).toBe(info.version);
    expect(manifest.version).toMatch(/^\d+\.\d+\.\d+(\.\d+)?$/);
    expect(EXTENSION_BUILD_INFO.version).toBe(info.version);
    expect(EXTENSION_BUILD_INFO.commit).toBe(info.commit);
  });

  it('clamps non-numeric or out-of-range build numbers for Chrome MV3 numeric version', () => {
    expect(formatManifestNumericVersion({ baseVersion: '1.2.3', build: '456' })).toBe(
      '1.2.3.456',
    );
    expect(
      formatManifestNumericVersion({ baseVersion: '1.2.3', build: '999999' }),
    ).toBe('1.2.3');
    expect(resolveExtensionBuildInfo({ baseVersion: '0.1.0', build: '7', commit: 'abcdef123456' })).toMatchObject({
      version: '0.1.0.7.abcdef123',
      shortHash: 'abcdef123',
    });
  });
});
