import type { ExtensionBuildInfo } from './buildinfo.ts';

export const EXTENSION_PERMISSIONS = [
  'activeTab',
  'sidePanel',
  'contextMenus',
  'scripting',
  'nativeMessaging',
  'identity',
  'storage',
] as const;

export const EXTENSION_OPTIONAL_PERMISSIONS = ['cookies', 'debugger'] as const;

export const EXTENSION_OPTIONAL_HOST_PERMISSIONS = [
  'https://*/*',
  'http://*/*',
] as const;

/**
 * Formats HUGO build info into a Chrome MV3 numeric manifest `version`
 * (`Major.Minor.Rel[.Build]`, each segment 0..65535). The full 5-part HUGO
 * version (`Major.Minor.Rel.Build.Hash`) is carried in `version_name`.
 */
export function formatManifestNumericVersion(
  info: Pick<ExtensionBuildInfo, 'baseVersion' | 'build'>,
): string {
  const parts = info.baseVersion
    .split('.')
    .slice(0, 3)
    .map((part) => {
      const n = Number.parseInt(part, 10);
      return Number.isFinite(n) && n >= 0 && n <= 65535 ? String(n) : '0';
    });
  while (parts.length < 3) {
    parts.push('0');
  }

  const buildNum = Number.parseInt(info.build, 10);
  if (Number.isFinite(buildNum) && buildNum >= 0 && buildNum <= 65535) {
    return `${parts.join('.')}.${buildNum}`;
  }
  return parts.join('.');
}

export function buildExtensionManifest(info: ExtensionBuildInfo) {
  return {
    name: 'HuGo',
    short_name: 'HuGo',
    description: 'Connect your browser to your local or cloud HuGo bots.',
    version: formatManifestNumericVersion(info),
    version_name: info.version,
    permissions: [...EXTENSION_PERMISSIONS],
    optional_permissions: [...EXTENSION_OPTIONAL_PERMISSIONS],
    optional_host_permissions: [...EXTENSION_OPTIONAL_HOST_PERMISSIONS],
    icons: {
      16: 'icon/16.png',
      32: 'icon/32.png',
      48: 'icon/48.png',
      128: 'icon/128.png',
    },
  };
}
