import { useState } from 'react';
import type { ToolFinishedData, ToolStartedData } from '@hugo/api-client-ts';
import {
  CollapsiblePanel,
  CollapsibleRoot,
  CollapsibleTrigger,
  StatusPill,
  type StatusTone,
} from '../ui';

export type ActivityItem =
  | { state: 'running'; data: ToolStartedData }
  | { state: 'finished'; data: ToolFinishedData };

export interface ActivityRowProps {
  activity: ActivityItem;
  defaultOpen?: boolean;
  onJumpToStream?: (callId: string) => void;
}

function activityTone(activity: ActivityItem): { tone: StatusTone; label: string } {
  if (activity.state === 'running') {
    return { tone: 'info', label: 'Running' };
  }
  switch (activity.data.outcome) {
    case 'ok':
      return { tone: 'ok', label: 'Done' };
    case 'denied':
      return { tone: 'warn', label: 'Denied' };
    case 'error':
      return { tone: 'error', label: 'Error' };
    default: {
      const _exhaustive: never = activity.data.outcome;
      return _exhaustive;
    }
  }
}

export function ActivityRow({
  activity,
  defaultOpen = false,
  onJumpToStream,
}: ActivityRowProps) {
  const [open, setOpen] = useState(defaultOpen);
  const { tone, label } = activityTone(activity);

  return (
    <CollapsibleRoot
      open={open}
      onOpenChange={setOpen}
      className="border"
      style={{
        backgroundColor: 'var(--hugo-fill-subtle)',
        borderColor: 'var(--hugo-fill-border)',
        borderRadius: 'var(--hugo-radius-md)',
      }}
    >
      <CollapsibleTrigger
        data-testid="activity-row"
        data-call-id={activity.data.call_id}
        className="flex items-center justify-between gap-2 px-3 py-2"
      >
        <div className="flex min-w-0 items-center gap-2">
          <code
            className="shrink-0"
            style={{
              color: 'var(--hugo-ink-code)',
              fontFamily: 'var(--hugo-type-font-mono)',
              fontSize: 'var(--hugo-type-mono-size)',
            }}
          >
            {activity.data.tool}
          </code>
          <span
            className="truncate"
            style={{
              color: 'var(--hugo-ink-primary)',
              fontSize: 'var(--hugo-type-body-size)',
            }}
          >
            {activity.data.summary}
          </span>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <StatusPill tone={tone} label={label} />
          <span
            aria-hidden="true"
            style={{ color: 'var(--hugo-ink-muted)', fontSize: 'var(--hugo-type-caption-size)' }}
          >
            {open ? 'Hide' : 'Details'}
          </span>
        </div>
      </CollapsibleTrigger>

      <CollapsiblePanel>
        <div
          data-testid="activity-row-detail"
          className="border-t px-3 py-2.5 space-y-1.5"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            fontSize: 'var(--hugo-type-caption-size)',
            color: 'var(--hugo-ink-secondary)',
          }}
        >
          <div>
            Kind: <code>{activity.data.kind}</code> · Policy decision:{' '}
            <code>{activity.data.decision}</code>
          </div>
          {activity.state === 'finished' && activity.data.duration_ms !== undefined && (
            <div>Duration: {activity.data.duration_ms} ms</div>
          )}
          {activity.state === 'finished' && activity.data.error !== undefined && (
            <div style={{ color: 'var(--hugo-status-error)' }}>Error: {activity.data.error}</div>
          )}
          {onJumpToStream !== undefined && (
            <button
              type="button"
              className="hugo-focus-ring underline cursor-pointer bg-transparent border-0 p-0"
              style={{ color: 'var(--hugo-ink-code)' }}
              onClick={() => onJumpToStream(activity.data.call_id)}
            >
              Jump to stream moment
            </button>
          )}
        </div>
      </CollapsiblePanel>
    </CollapsibleRoot>
  );
}
