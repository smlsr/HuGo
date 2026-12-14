import { useEffect, useRef, useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { usePermissions } from '../app/auth';
import { Button, StatusPill, type StatusTone } from '../components/ui';
import type { EventStreamState, RuntimeConnectivitySummary } from './runtimeStatus';

export interface RuntimeConnectivityBarProps {
  readonly summary: RuntimeConnectivitySummary;
}

function eventStreamBadge(state: EventStreamState): { label: string; tone: StatusTone } {
  switch (state) {
    case 'live':
      return { label: 'Live', tone: 'ok' };
    case 'polling':
      return { label: 'Polling', tone: 'info' };
    case 'offline':
      return { label: 'Offline', tone: 'warn' };
    default: {
      const _exhaustive: never = state;
      return _exhaustive;
    }
  }
}

function dotColorForTone(tone: StatusTone): string {
  switch (tone) {
    case 'ok':
      return 'var(--hugo-status-ok)';
    case 'warn':
      return 'var(--hugo-status-warn)';
    case 'error':
      return 'var(--hugo-status-error)';
    case 'info':
      return 'var(--hugo-status-info)';
    case 'idle':
      return 'var(--hugo-status-idle)';
    default: {
      const _exhaustive: never = tone;
      return _exhaustive;
    }
  }
}

/**
 * Upper-right Bot Server & Companion connectivity indicator replacing the
 * ambiguous bare "Connected" pill (`CR-028`). Opens an inspectable popover
 * listing connected vs offline local `hugod` Bot Servers (with named bots),
 * Companions across platforms, pairing shortcuts, and secondary event-stream state.
 */
export function RuntimeConnectivityBar({ summary }: RuntimeConnectivityBarProps) {
  const [open, setOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const popoverRef = useRef<HTMLDivElement | null>(null);
  const navigate = useNavigate();
  const { hasPermission } = usePermissions();

  const canWriteDevices = hasPermission('device', 'write');
  const canReadDevices = hasPermission('device', 'read');
  const canReadComputers = hasPermission('computer', 'read');

  useEffect(() => {
    if (!open) return;
    popoverRef.current?.focus();

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false);
        triggerRef.current?.focus();
      }
    };
    const handlePointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        event.target instanceof Node &&
        !containerRef.current.contains(event.target)
      ) {
        setOpen(false);
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    document.addEventListener('mousedown', handlePointerDown);
    return () => {
      document.removeEventListener('keydown', handleKeyDown);
      document.removeEventListener('mousedown', handlePointerDown);
    };
  }, [open]);

  const streamInfo = eventStreamBadge(summary.eventStreamState);
  const triggerTone: StatusTone = summary.isLoading ? 'info' : summary.summaryTone;
  const triggerLabel = summary.isLoading ? 'Checking Bot Servers…' : summary.summaryLabel;

  return (
    <div ref={containerRef} className="relative">
      <button
        ref={triggerRef}
        type="button"
        data-testid="runtime-status-trigger"
        data-connected-bot-servers={summary.connectedBotServers}
        data-connected-companions={summary.connectedCompanions}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen((prev) => !prev)}
        className="hugo-focus-ring hugo-transition inline-flex cursor-pointer items-center gap-2 border text-xs font-medium"
        style={{
          borderRadius: 'var(--hugo-radius-pill)',
          paddingInline: '14px',
          paddingBlock: '6px',
          borderColor: dotColorForTone(triggerTone),
          backgroundColor: 'var(--hugo-fill-control)',
          color: 'var(--hugo-ink-primary)',
        }}
      >
        <span
          aria-hidden="true"
          className="inline-block h-2 w-2 shrink-0 rounded-full"
          style={{ backgroundColor: dotColorForTone(triggerTone) }}
        />
        <span>{triggerLabel}</span>
      </button>

      {open && (
        <div
          ref={popoverRef}
          tabIndex={-1}
          role="dialog"
          aria-label="Bot Server and Companion connectivity"
          data-testid="runtime-status-popover"
          className="hugo-focus-ring absolute right-0 top-full z-50 mt-2 w-96 max-w-[92vw] space-y-4 border p-4 shadow-xl"
          style={{
            backgroundColor: 'var(--hugo-surface-elevated)',
            borderColor: 'var(--hugo-fill-border-strong)',
            borderRadius: 'var(--hugo-radius-lg)',
            color: 'var(--hugo-ink-primary)',
          }}
        >
          <div className="flex items-start justify-between gap-2">
            <div>
              <h2 className="m-0 text-sm font-semibold">Bot Servers &amp; Companions</h2>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Live status of local host daemons (hugod) and paired companions.
              </p>
            </div>
            <div className="flex items-center gap-1">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="runtime-status-refresh"
                onClick={() => summary.refetch()}
              >
                Refresh
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="runtime-status-close"
                aria-label="Close connectivity popover"
                onClick={() => {
                  setOpen(false);
                  triggerRef.current?.focus();
                }}
              >
                Close
              </Button>
            </div>
          </div>

          {summary.isError && (
            <div
              role="alert"
              data-testid="runtime-status-error"
              className="border px-3 py-2 text-xs"
              style={{
                borderRadius: 'var(--hugo-radius-sm)',
                borderColor: 'var(--hugo-status-error)',
                backgroundColor: 'var(--hugo-status-error-surface)',
                color: 'var(--hugo-status-error)',
              }}
            >
              Unable to verify live Bot Server and Companion status right now. Click Refresh to retry.
            </div>
          )}

          {/* Section 1: Local / Host Bot Servers */}
          <div data-testid="runtime-bot-servers-section" className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span
                className="text-xs font-semibold uppercase tracking-wide"
                style={{ color: 'var(--hugo-ink-muted)' }}
              >
                Local / Host Bot Servers (hugod)
              </span>
              <StatusPill
                tone={summary.connectedBotServers > 0 ? 'ok' : summary.isError ? 'error' : 'warn'}
                label={`${summary.connectedBotServers} connected`}
              />
            </div>

            {summary.botServers.length === 0 ? (
              <p
                data-testid="runtime-bot-servers-empty"
                className="m-0 border px-2.5 py-2 text-xs"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  color: 'var(--hugo-ink-secondary)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                {summary.isError
                  ? 'Could not load Bot Servers. Retry to check connectivity.'
                  : 'No Local Bot Server (hugod) connected. Connect a Bot Server to create and run local bots and tasks.'}
              </p>
            ) : (
              <ul
                data-testid="runtime-bot-servers-list"
                className="m-0 list-none space-y-1.5 p-0"
              >
                {summary.botServers.map((server) => (
                  <li
                    key={server.id}
                    data-testid="runtime-bot-server-row"
                    className="space-y-1 border px-2.5 py-2 text-xs"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: 'var(--hugo-surface-card)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="min-w-0">
                        <div className="truncate font-semibold">{server.name}</div>
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>
                          {server.kindLabel}
                          {server.version ? ` · v${server.version}` : ''}
                        </div>
                      </div>
                      <StatusPill
                        tone={
                          server.connected
                            ? 'ok'
                            : server.reauthRequired
                              ? 'warn'
                              : 'idle'
                        }
                        label={
                          server.connected
                            ? 'Connected'
                            : server.reauthRequired
                              ? 'Re-auth required'
                              : 'Offline'
                        }
                      />
                    </div>
                    {server.bots.length > 0 && (
                      <div
                        data-testid="runtime-bot-server-bots"
                        style={{ color: 'var(--hugo-ink-secondary)' }}
                      >
                        Named bots: {server.bots.map((b) => b.name).join(', ')}
                      </div>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </div>

          {/* Section 2: Companions */}
          <div data-testid="runtime-companions-section" className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span
                className="text-xs font-semibold uppercase tracking-wide"
                style={{ color: 'var(--hugo-ink-muted)' }}
              >
                Companions (macOS, Windows, Linux, iOS, Android, CLI)
              </span>
              <StatusPill
                tone={summary.connectedCompanions > 0 ? 'ok' : 'idle'}
                label={`${summary.connectedCompanions} connected`}
              />
            </div>

            {summary.companions.length === 0 ? (
              <p
                data-testid="runtime-companions-empty"
                className="m-0 border px-2.5 py-2 text-xs"
                style={{
                  borderColor: 'var(--hugo-fill-border)',
                  backgroundColor: 'var(--hugo-fill-subtle)',
                  color: 'var(--hugo-ink-secondary)',
                  borderRadius: 'var(--hugo-radius-sm)',
                }}
              >
                No Companions connected yet. Pair a desktop, mobile, CLI, or sandbox companion.
              </p>
            ) : (
              <ul
                data-testid="runtime-companions-list"
                className="m-0 list-none space-y-1.5 p-0"
              >
                {summary.companions.map((comp) => (
                  <li
                    key={comp.id}
                    data-testid="runtime-companion-row"
                    className="space-y-1 border px-2.5 py-2 text-xs"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: 'var(--hugo-surface-card)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <div className="min-w-0">
                        <div className="truncate font-semibold">{comp.name}</div>
                        <div style={{ color: 'var(--hugo-ink-muted)' }}>
                          {comp.platformLabel}
                          {comp.version ? ` · v${comp.version}` : ''}
                        </div>
                      </div>
                      <StatusPill
                        tone={
                          comp.connected
                            ? 'ok'
                            : comp.reauthRequired
                              ? 'warn'
                              : 'idle'
                        }
                        label={comp.stateLabel}
                      />
                    </div>
                    {comp.bots.length > 0 && (
                      <div style={{ color: 'var(--hugo-ink-secondary)' }}>
                        Assigned bots: {comp.bots.map((b) => b.name).join(', ')}
                      </div>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </div>

          {/* Pairing / Management Actions */}
          <div className="flex flex-wrap items-center gap-2 pt-1">
            {(canWriteDevices || canReadDevices) && (
              <Button
                type="button"
                size="sm"
                variant="primary"
                data-testid="runtime-pair-bot-server"
                onClick={() => {
                  setOpen(false);
                  void navigate({ to: canWriteDevices ? '/link' : '/devices' });
                }}
              >
                Pair Local Bot Server
              </Button>
            )}
            {canReadComputers && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                data-testid="runtime-manage-companions"
                onClick={() => {
                  setOpen(false);
                  void navigate({ to: '/companions' });
                }}
              >
                Manage Companions
              </Button>
            )}
          </div>

          {/* Secondary Platform Event Stream status line */}
          <div
            data-testid="runtime-event-stream-status"
            className="flex items-center justify-between gap-2 border-t pt-2.5 text-xs"
            style={{
              borderColor: 'var(--hugo-fill-border)',
              color: 'var(--hugo-ink-muted)',
            }}
          >
            <span>Platform Event Stream</span>
            <StatusPill tone={streamInfo.tone} label={streamInfo.label} />
          </div>
        </div>
      )}
    </div>
  );
}
