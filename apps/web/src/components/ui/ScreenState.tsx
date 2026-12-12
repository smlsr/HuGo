import type { ReactNode } from 'react';
import { Button } from './Button';
import { Card } from './Card';
import { StatusPill } from './StatusPill';

export type ScreenLifecycleState = 'loading' | 'empty' | 'error' | 'ready' | 'offline';

export interface ScreenStateProps {
  state: ScreenLifecycleState;
  emptyTitle?: string;
  emptyDescription?: string;
  errorMessage?: string;
  onRetry?: () => void;
  retryTestId?: string;
  children?: ReactNode;
}

export function Skeleton({ className }: { className?: string }) {
  return (
    <div
      aria-hidden="true"
      className={className ?? 'h-4 w-full animate-pulse'}
      style={{
        backgroundColor: 'var(--hugo-fill-muted)',
        borderRadius: 'var(--hugo-radius-sm)',
      }}
    />
  );
}

export function ScreenState({
  state,
  emptyTitle = 'Nothing here yet',
  emptyDescription,
  errorMessage = 'Something went wrong.',
  onRetry,
  retryTestId,
  children,
}: ScreenStateProps) {
  switch (state) {
    case 'loading':
      return (
        <Card data-state="loading" aria-busy="true">
          <div className="space-y-2">
            <StatusPill tone="info" label="Loading" />
            <Skeleton className="h-4 w-2/3" />
            <Skeleton className="h-4 w-1/2" />
          </div>
        </Card>
      );
    case 'empty':
      return (
        <Card data-state="empty">
          <div className="space-y-2">
            <StatusPill tone="idle" label="Empty" />
            <p className="m-0 font-medium">{emptyTitle}</p>
            {emptyDescription !== undefined && (
              <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
                {emptyDescription}
              </p>
            )}
          </div>
        </Card>
      );
    case 'error':
      return (
        <Card data-state="error" role="alert">
          <div className="space-y-3">
            <StatusPill tone="error" label="Error" />
            <p className="m-0" style={{ color: 'var(--hugo-status-error)' }}>
              {errorMessage}
            </p>
            {onRetry !== undefined && (
              <Button data-testid={retryTestId} onClick={onRetry}>
                Retry
              </Button>
            )}
          </div>
        </Card>
      );
    case 'offline':
      return (
        <Card data-state="offline" role="status">
          <div className="space-y-2">
            <StatusPill tone="warn" label="Offline" />
            <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
              Connection lost. Changes will sync when back online.
            </p>
            {children}
          </div>
        </Card>
      );
    case 'ready':
      return <>{children}</>;
    default: {
      const _exhaustive: never = state;
      return _exhaustive;
    }
  }
}
