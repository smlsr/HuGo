import type { CSSProperties, HTMLAttributes } from 'react';
import { cn } from './cn';

export type StatusTone = 'ok' | 'warn' | 'error' | 'info' | 'idle';

export interface StatusPillProps extends Omit<HTMLAttributes<HTMLSpanElement>, 'children'> {
  tone: StatusTone;
  /** Required visible text label: status is never communicated by colour alone. */
  label: string;
}

function getToneVars(tone: StatusTone): { fg: string; bg: string } {
  switch (tone) {
    case 'ok':
      return { fg: 'var(--hugo-status-ok)', bg: 'var(--hugo-status-ok-surface)' };
    case 'warn':
      return { fg: 'var(--hugo-status-warn)', bg: 'var(--hugo-status-warn-surface)' };
    case 'error':
      return { fg: 'var(--hugo-status-error)', bg: 'var(--hugo-status-error-surface)' };
    case 'info':
      return { fg: 'var(--hugo-status-info)', bg: 'var(--hugo-status-info-surface)' };
    case 'idle':
      return { fg: 'var(--hugo-status-idle)', bg: 'var(--hugo-status-idle-surface)' };
    default: {
      const _exhaustive: never = tone;
      return _exhaustive;
    }
  }
}

export function StatusPill({ tone, label, className, style, ...props }: StatusPillProps) {
  const { fg, bg } = getToneVars(tone);
  const pillStyle: CSSProperties = {
    color: fg,
    backgroundColor: bg,
    borderColor: fg,
    borderRadius: 'var(--hugo-radius-pill)',
    fontSize: 'var(--hugo-type-caption-size)',
    lineHeight: 1.35,
    paddingLeft: 'var(--hugo-pill-padding-x, 12px)',
    paddingRight: 'var(--hugo-pill-padding-x, 12px)',
    paddingTop: 'var(--hugo-pill-padding-y, 4px)',
    paddingBottom: 'var(--hugo-pill-padding-y, 4px)',
    gap: '6px',
    boxSizing: 'border-box',
    ...style,
  };

  return (
    <span
      role="status"
      data-tone={tone}
      className={cn('hugo-pill inline-flex items-center border font-medium', className)}
      style={pillStyle}
      {...props}
    >
      <span
        aria-hidden="true"
        className="inline-block h-2 w-2 rounded-full"
        style={{ backgroundColor: fg }}
      />
      <span>{label}</span>
    </span>
  );
}
