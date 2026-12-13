import type { CSSProperties } from 'react';
import { cn } from './cn';
import { StatusPill, type StatusTone } from './StatusPill';

export type BotIdentityColor =
  | 'teal'
  | 'indigo'
  | 'emerald'
  | 'sky'
  | 'violet'
  | 'amber'
  | 'coral'
  | 'rose';

export interface RosterRowProps {
  id: string;
  name: string;
  identity?: BotIdentityColor;
  statusTone: StatusTone;
  statusLabel: string;
  activitySummary?: string;
  deviceLabel?: string;
  unreadCount?: number;
  selected?: boolean;
  onSelect: (id: string) => void;
}

export function getBotAccentVar(identity: BotIdentityColor): string {
  switch (identity) {
    case 'teal':
      return 'var(--hugo-identity-teal)';
    case 'indigo':
      return 'var(--hugo-identity-indigo)';
    case 'emerald':
      return 'var(--hugo-identity-emerald)';
    case 'sky':
      return 'var(--hugo-identity-sky)';
    case 'violet':
      return 'var(--hugo-identity-violet)';
    case 'amber':
      return 'var(--hugo-identity-amber)';
    case 'coral':
      return 'var(--hugo-identity-coral)';
    case 'rose':
      return 'var(--hugo-identity-rose)';
    default: {
      const _exhaustive: never = identity;
      return _exhaustive;
    }
  }
}

export function RosterRow({
  id,
  name,
  identity = 'teal',
  statusTone,
  statusLabel,
  activitySummary,
  deviceLabel,
  unreadCount = 0,
  selected = false,
  onSelect,
}: RosterRowProps) {
  const accent = getBotAccentVar(identity);
  const rowStyle = {
    '--hugo-bot-accent': accent,
    backgroundColor: selected ? 'var(--hugo-fill-control-active)' : 'var(--hugo-surface-card)',
    borderColor: selected ? accent : 'var(--hugo-fill-border)',
    borderRadius: 'var(--hugo-radius-md)',
    color: 'var(--hugo-ink-primary)',
    minHeight: 'var(--hugo-control-height-lg)',
  } as CSSProperties;

  return (
    <button
      type="button"
      data-testid="roster-row"
      data-bot-id={id}
      aria-current={selected ? 'true' : undefined}
      onClick={() => onSelect(id)}
      className={cn(
        'hugo-focus-ring hugo-transition flex w-full items-center justify-between gap-3 border px-3 py-2 text-left cursor-pointer',
      )}
      style={rowStyle}
    >
      <div className="flex min-w-0 items-center gap-2.5">
        <span
          aria-hidden="true"
          className="inline-flex h-7 w-7 shrink-0 items-center justify-center font-semibold"
          style={{
            backgroundColor: accent,
            color: 'var(--hugo-ink-inverse)',
            borderRadius: 'var(--hugo-radius-pill)',
            fontSize: 'var(--hugo-type-caption-size)',
          }}
        >
          {name.slice(0, 1).toUpperCase()}
        </span>
        <div className="min-w-0">
          <div className="truncate font-medium">{name}</div>
          {activitySummary !== undefined && (
            <div
              className="truncate"
              style={{
                color: 'var(--hugo-ink-secondary)',
                fontSize: 'var(--hugo-type-caption-size)',
              }}
            >
              {activitySummary}
            </div>
          )}
        </div>
      </div>

      <div className="flex shrink-0 items-center gap-2">
        {deviceLabel !== undefined && (
          <span
            className="px-3 py-1 font-mono"
            style={{
              backgroundColor: 'var(--hugo-fill-muted)',
              color: 'var(--hugo-ink-secondary)',
              borderRadius: 'var(--hugo-radius-xs)',
              fontSize: 'var(--hugo-type-caption-size)',
            }}
          >
            {deviceLabel}
          </span>
        )}
        <StatusPill tone={statusTone} label={statusLabel} />
        {unreadCount > 0 && (
          <span
            aria-label={`${unreadCount} unread`}
            className="inline-flex min-w-6 items-center justify-center px-2 py-0.5 font-semibold"
            style={{
              backgroundColor: accent,
              color: 'var(--hugo-ink-inverse)',
              borderRadius: 'var(--hugo-radius-pill)',
              fontSize: 'var(--hugo-type-caption-size)',
            }}
          >
            {unreadCount}
          </span>
        )}
      </div>
    </button>
  );
}
