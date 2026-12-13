import { useState } from 'react';
import {
  EXTENSION_BUILD_INFO,
  formatExtensionDiagnostics,
  type ExtensionBuildInfo,
} from './buildinfo';

export interface ExtensionAboutPanelProps {
  buildInfo?: ExtensionBuildInfo;
  onCopy?: (text: string) => Promise<void> | void;
}

/**
 * Options page About section displaying build-time stamped version metadata
 * (`data-testid="ext-about-version"`) and clipboard diagnostics copy
 * (`data-testid="ext-version-copy"`, docs/spec/VERSIONING.md §V12).
 */
export function ExtensionAboutPanel({
  buildInfo = EXTENSION_BUILD_INFO,
  onCopy,
}: ExtensionAboutPanelProps) {
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const diagnostics = formatExtensionDiagnostics(buildInfo);

  const handleCopy = async () => {
    try {
      if (onCopy) {
        await onCopy(diagnostics);
      } else if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(diagnostics);
      } else {
        throw new Error('Clipboard API unavailable');
      }
      setCopyState('copied');
    } catch {
      setCopyState('failed');
    }
  };

  return (
    <section aria-label="About HuGo Browser Extension" className="space-y-3 rounded border p-4 text-sm">
      <header>
        <h2 className="m-0 text-base font-semibold">About HuGo Extension</h2>
        <p className="mt-1 text-xs">
          Build-time stamped version metadata from root VERSION.
        </p>
      </header>

      <dl className="m-0 space-y-1.5 text-xs">
        <div className="flex items-center justify-between gap-4">
          <dt>Version</dt>
          <dd data-testid="ext-about-version" className="m-0 font-mono font-semibold">
            v{buildInfo.version}
          </dd>
        </div>
        <div className="flex items-center justify-between gap-4">
          <dt>Build</dt>
          <dd className="m-0 font-mono">#{buildInfo.build}</dd>
        </div>
        <div className="flex items-center justify-between gap-4">
          <dt>Commit</dt>
          <dd className="m-0 font-mono" title={buildInfo.commit}>
            {buildInfo.shortHash}
          </dd>
        </div>
        <div className="flex items-center justify-between gap-4">
          <dt>Build Date</dt>
          <dd className="m-0 font-mono">{buildInfo.buildDate}</dd>
        </div>
      </dl>

      <div className="pt-1">
        <button
          type="button"
          data-testid="ext-version-copy"
          onClick={() => void handleCopy()}
          className="cursor-pointer rounded border px-3 py-1.5 text-xs font-medium"
        >
          {copyState === 'copied'
            ? 'Copied'
            : copyState === 'failed'
              ? 'Copy failed'
              : 'Copy version info'}
        </button>
      </div>
    </section>
  );
}
