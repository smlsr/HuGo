import { useEffect, useState } from 'react';
import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { Link } from '@tanstack/react-router';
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

function parityPillStyle(parity: FleetParityStatus): React.CSSProperties {
  switch (parity) {
    case 'MATCH':
      return {
        borderColor: 'var(--hugo-status-ok, #10b981)',
        backgroundColor: 'var(--hugo-status-ok-surface, rgba(16, 185, 129, 0.15))',
        color: 'var(--hugo-status-ok, #6ee7b7)',
      };
    case 'DRIFT':
      return {
        borderColor: 'var(--hugo-status-warn, #f59e0b)',
        backgroundColor: 'var(--hugo-status-warn-surface, rgba(245, 158, 11, 0.15))',
        color: 'var(--hugo-status-warn, #fcd34d)',
      };
    case 'UNREACHABLE':
      return {
        borderColor: 'var(--hugo-status-error, #f43f5e)',
        backgroundColor: 'var(--hugo-status-error-surface, rgba(244, 63, 94, 0.15))',
        color: 'var(--hugo-status-error, #fda4af)',
      };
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

  const rowBorderStyle = { borderColor: 'var(--hugo-fill-border, #1e293b)' };
  const labelStyle = { color: 'var(--hugo-ink-secondary, #94a3b8)' };

  return (
    <BaseDialog.Root open={open} onOpenChange={onOpenChange}>
      <BaseDialog.Portal>
        <BaseDialog.Backdrop
          className="fixed inset-0 z-40"
          style={{ backgroundColor: 'var(--hugo-surface-overlay, rgba(2, 6, 23, 0.72))' }}
        />
        <BaseDialog.Popup
          data-testid="about-dialog"
          className="fixed left-1/2 top-1/2 z-50 w-full max-w-lg -translate-x-1/2 -translate-y-1/2 border p-6 shadow-xl"
          style={{
            backgroundColor: 'var(--hugo-surface-elevated, #0f172a)',
            borderColor: 'var(--hugo-fill-border-strong, #334155)',
            borderRadius: 'var(--hugo-radius-xl, 12px)',
            color: 'var(--hugo-ink-primary, #f8fafc)',
          }}
        >
          <BaseDialog.Title
            className="m-0 mb-2 text-lg font-semibold"
            style={{
              fontSize: 'var(--hugo-type-heading-size, 1.125rem)',
              lineHeight: 'var(--hugo-type-heading-line-height, 1.4)',
              fontWeight: 'var(--hugo-type-heading-weight, 600)',
            }}
          >
            About HuGo
          </BaseDialog.Title>
          <BaseDialog.Description
            className="m-0 mb-4 text-sm"
            style={{
              fontSize: 'var(--hugo-type-body-size, 0.875rem)',
              color: 'var(--hugo-ink-secondary, #94a3b8)',
            }}
          >
            Build-time version metadata and live backend fleet parity.
          </BaseDialog.Description>

          <dl className="m-0 space-y-2 text-sm">
            <div className="flex items-center justify-between gap-4 border-b pb-2" style={rowBorderStyle}>
              <dt style={labelStyle}>Version</dt>
              <dd className="m-0 font-mono font-semibold" data-testid="about-dialog-version">
                {buildInfo.version}
              </dd>
            </div>
            <div className="flex items-center justify-between gap-4 border-b pb-2" style={rowBorderStyle}>
              <dt style={labelStyle}>Build</dt>
              <dd className="m-0 font-mono">#{buildInfo.build}</dd>
            </div>
            <div className="flex items-center justify-between gap-4 border-b pb-2" style={rowBorderStyle}>
              <dt style={labelStyle}>Commit</dt>
              <dd className="m-0 font-mono" title={buildInfo.commit}>
                {buildInfo.shortHash}
              </dd>
            </div>
            <div className="flex items-center justify-between gap-4 border-b pb-2" style={rowBorderStyle}>
              <dt style={labelStyle}>Build Date</dt>
              <dd className="m-0 font-mono">{buildInfo.buildDate}</dd>
            </div>
            <div className="flex items-center justify-between gap-4 border-b pb-2" style={rowBorderStyle}>
              <dt style={labelStyle}>Connected API</dt>
              <dd className="m-0 text-right font-mono" data-testid="about-dialog-api-version">
                <span>{api.version}</span>
                {api.commit !== '—' && (
                  <span className="ml-1.5 text-xs" style={labelStyle}>
                    ({api.commit})
                  </span>
                )}
              </dd>
            </div>
            <div className="flex items-center justify-between gap-4 pb-1">
              <dt style={labelStyle}>Fleet Parity</dt>
              <dd className="m-0">
                <span
                  data-testid="about-dialog-parity"
                  role="status"
                  className="hugo-pill inline-flex items-center rounded-full border px-3 py-1 text-xs font-semibold"
                  style={{
                    ...parityPillStyle(parity),
                    paddingInline: 'var(--hugo-pill-padding-x, 12px)',
                    paddingBlock: 'var(--hugo-pill-padding-y, 4px)',
                  }}
                >
                  {parity}
                </span>
              </dd>
            </div>
          </dl>

          <div className="mt-5 flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                data-testid="about-version-copy"
                onClick={() => void handleCopy()}
                className="hugo-focus-ring hugo-transition cursor-pointer border px-3.5 py-1.5 text-xs font-medium"
                style={{
                  borderColor: 'var(--hugo-fill-border-strong, #334155)',
                  backgroundColor: 'var(--hugo-fill-control, #1e293b)',
                  color: 'var(--hugo-ink-primary, #f8fafc)',
                  borderRadius: 'var(--hugo-radius-md, 6px)',
                  paddingInline: '14px',
                  paddingBlock: '6px',
                }}
              >
                {copyState === 'copied'
                  ? 'Copied'
                  : copyState === 'failed'
                    ? 'Copy failed'
                    : 'Copy version info'}
              </button>
              <Link
                to="/health"
                data-testid="about-open-health"
                onClick={() => {
                  onOpenChange(false);
                  onOpenHealth?.();
                }}
                className="hugo-focus-ring hugo-transition inline-flex items-center border text-xs font-medium"
                style={{
                  borderColor: 'var(--hugo-fill-border-strong, #334155)',
                  backgroundColor: 'var(--hugo-fill-control, #1e293b)',
                  color: 'var(--hugo-ink-primary, #f8fafc)',
                  borderRadius: 'var(--hugo-radius-md, 6px)',
                  paddingInline: '14px',
                  paddingBlock: '6px',
                }}
              >
                System Health
              </Link>
            </div>
            <BaseDialog.Close
              data-testid="about-dialog-close"
              className="hugo-focus-ring hugo-transition cursor-pointer border text-xs font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border, #1e293b)',
                backgroundColor: 'transparent',
                color: 'var(--hugo-ink-secondary, #94a3b8)',
                borderRadius: 'var(--hugo-radius-md, 6px)',
                paddingInline: '14px',
                paddingBlock: '6px',
              }}
            >
              Close
            </BaseDialog.Close>
          </div>
        </BaseDialog.Popup>
      </BaseDialog.Portal>
    </BaseDialog.Root>
  );
}
