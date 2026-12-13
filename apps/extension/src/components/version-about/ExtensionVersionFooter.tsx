import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from './buildinfo';

export interface ExtensionVersionFooterProps {
  buildInfo?: ExtensionBuildInfo;
  onOpenOptions?: () => void;
}

/**
 * Compact popup footer displaying the build-time stamped 5-part version
 * (`data-testid="ext-version-footer"`, docs/spec/VERSIONING.md §V12).
 */
export function ExtensionVersionFooter({
  buildInfo = EXTENSION_BUILD_INFO,
  onOpenOptions,
}: ExtensionVersionFooterProps) {
  return (
    <footer
      data-testid="ext-version-footer"
      className="flex items-center justify-between gap-2 border-t px-3 py-2 text-xs"
    >
      <span className="font-mono" title={`Commit ${buildInfo.shortHash} · Built ${buildInfo.buildDate}`}>
        v{buildInfo.version}
      </span>
      {onOpenOptions && (
        <button
          type="button"
          data-testid="ext-open-about"
          onClick={onOpenOptions}
          className="cursor-pointer underline-offset-2 hover:underline"
        >
          About
        </button>
      )}
    </footer>
  );
}
