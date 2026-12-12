import { useEffect, useState } from 'react';
import { Link } from '@tanstack/react-router';
import {
  Button,
  DialogClose,
  DialogContent,
  DialogRoot,
  StatusPill,
} from '../ui';
import {
  isUnreachable,
  isVersionMatch,
  type FleetReport,
  type UiBuildInfo,
} from '../../lib/buildinfo';

export interface ApiVersionHeaders {
  version: string | null;
  commit: string | null;
}

export type FleetParityStatus = 'MATCH' | 'DRIFT' | 'UNREACHABLE';

export interface AboutHugoDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  buildInfo: UiBuildInfo;
  fleet?: FleetReport;
  apiHeaders?: ApiVersionHeaders;
  onCopy?: (text: string) => Promise<void> | void;
  onOpenHealth?: () => void;
}

export function resolveApiVersionInfo(
  fleet?: FleetReport,
  apiHeaders?: ApiVersionHeaders,
): { version: string; commit: string; reachable: boolean } {
  const headerVersion = apiHeaders?.version?.trim() || '';
  const headerCommit = apiHeaders?.commit?.trim() || '';
  const fleetReachable = fleet !== undefined && !isUnreachable(fleet);
  const fleetVersion = fleetReachable ? fleet.version.trim() : '';
  const fleetCommit = fleetReachable ? (fleet.shortHash?.trim() ?? '') : '';

  const version = headerVersion || fleetVersion;
  const commit = headerCommit || fleetCommit;
  const reachable = version !== '' && version !== 'unreachable';

  return {
    version: reachable ? version : 'unreachable',
    commit: reachable && commit ? commit : '—',
    reachable,
  };
}

export function resolveFleetParity(
  buildInfo: UiBuildInfo,
  fleet?: FleetReport,
  apiHeaders?: ApiVersionHeaders,
): FleetParityStatus {
  const api = resolveApiVersionInfo(fleet, apiHeaders);
  if (!api.reachable) {
    return 'UNREACHABLE';
  }
  const matched = isVersionMatch(
    { version: api.version, shortHash: api.commit === '—' ? undefined : api.commit },
    buildInfo.version,
    buildInfo.shortHash,
  );
  return matched ? 'MATCH' : 'DRIFT';
}

export function formatWebDiagnostics(
  buildInfo: UiBuildInfo,
  fleet?: FleetReport,
  apiHeaders?: ApiVersionHeaders,
): string {
  const api = resolveApiVersionInfo(fleet, apiHeaders);
  const parity = resolveFleetParity(buildInfo, fleet, apiHeaders);
  return [
    `HuGo Web v${buildInfo.version}`,
    `Build: #${buildInfo.build}`,
    `Commit: ${buildInfo.shortHash}`,
    `Built: ${buildInfo.buildDate}`,
    `API: ${api.version} (${api.commit})`,
    `Parity: ${parity}`,
  ].join(' | ');
}

function parityPillTone(parity: FleetParityStatus): 'ok' | 'warn' | 'error' {
  switch (parity) {
    case 'MATCH':
      return 'ok';
    case 'DRIFT':
      return 'warn';
    case 'UNREACHABLE':
      return 'error';
    default: {
      const _exhaustive: never = parity;
      return _exhaustive;
    }
  }
}

export function AboutHugoDialog({
  open,
  onOpenChange,
  buildInfo,
  fleet,
  apiHeaders,
  onCopy,
  onOpenHealth,
}: AboutHugoDialogProps) {
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');

  useEffect(() => {
    if (!open) {
      setCopyState('idle');
    }
  }, [open]);

  const api = resolveApiVersionInfo(fleet, apiHeaders);
  const parity = resolveFleetParity(buildInfo, fleet, apiHeaders);
  const diagnostics = formatWebDiagnostics(buildInfo, fleet, apiHeaders);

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
    <DialogRoot open={open} onOpenChange={onOpenChange}>
      <DialogContent
        title="About HuGo"
        description="Build-time version metadata and live backend fleet parity."
        data-testid="about-dialog"
      >
        <dl className="m-0 space-y-2 text-sm">
          <div className="flex items-center justify-between gap-4 border-b pb-2" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Version</dt>
            <dd className="m-0 font-mono font-semibold" data-testid="about-dialog-version">
              {buildInfo.version}
            </dd>
          </div>
          <div className="flex items-center justify-between gap-4 border-b pb-2" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Build</dt>
            <dd className="m-0 font-mono">#{buildInfo.build}</dd>
          </div>
          <div className="flex items-center justify-between gap-4 border-b pb-2" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Commit</dt>
            <dd className="m-0 font-mono" title={buildInfo.commit}>
              {buildInfo.shortHash}
            </dd>
          </div>
          <div className="flex items-center justify-between gap-4 border-b pb-2" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Build Date</dt>
            <dd className="m-0 font-mono">{buildInfo.buildDate}</dd>
          </div>
          <div className="flex items-center justify-between gap-4 border-b pb-2" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Connected API</dt>
            <dd className="m-0 text-right font-mono" data-testid="about-dialog-api-version">
              <span>{api.version}</span>
              {api.commit !== '—' && (
                <span className="ml-1.5 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  ({api.commit})
                </span>
              )}
            </dd>
          </div>
          <div className="flex items-center justify-between gap-4 pb-1">
            <dt style={{ color: 'var(--hugo-ink-secondary)' }}>Fleet Parity</dt>
            <dd className="m-0">
              <StatusPill
                data-testid="about-dialog-parity"
                tone={parityPillTone(parity)}
                label={parity}
              />
            </dd>
          </div>
        </dl>

        <div className="mt-5 flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              data-testid="about-version-copy"
              onClick={() => void handleCopy()}
            >
              {copyState === 'copied'
                ? 'Copied'
                : copyState === 'failed'
                  ? 'Copy failed'
                  : 'Copy version info'}
            </Button>
            <Link
              to="/health"
              data-testid="about-open-health"
              onClick={() => {
                onOpenChange(false);
                onOpenHealth?.();
              }}
              className="hugo-focus-ring hugo-transition inline-flex items-center border px-3 py-1.5 text-xs font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border-strong)',
                backgroundColor: 'var(--hugo-fill-control)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-md)',
              }}
            >
              System Health
            </Link>
          </div>
          <DialogClose
            data-testid="about-dialog-close"
            className="hugo-focus-ring hugo-transition cursor-pointer border px-3 py-1.5 text-xs font-medium"
            style={{
              borderColor: 'var(--hugo-fill-border)',
              backgroundColor: 'transparent',
              color: 'var(--hugo-ink-secondary)',
              borderRadius: 'var(--hugo-radius-md)',
            }}
          >
            Close
          </DialogClose>
        </div>
      </DialogContent>
    </DialogRoot>
  );
}
