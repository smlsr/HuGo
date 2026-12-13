import { Button, Card, ScreenState, StatusPill } from '../../components/ui';
import type { ScreenLifecycleState } from '../../components/ui/ScreenState';
import {
  isHumanNotificationEndpoint,
  sanitizeActionUrl,
  sanitizeMediaUrl,
  type NotificationEndpoint,
  type NotificationMessage,
  type NotificationPriority,
} from './api';

export interface NotificationCenterProps {
  state: ScreenLifecycleState;
  notifications: readonly NotificationMessage[];
  endpoints?: readonly NotificationEndpoint[];
  errorMessage?: string;
  onRetry?: () => void;
  onMarkRead?: (notificationId: string) => void;
  onOpenAction?: (actionUrl: string, notification: NotificationMessage) => void;
}

function priorityBadge(priority: NotificationPriority): {
  tone: 'idle' | 'info' | 'warn' | 'error';
  label: string;
} {
  switch (priority) {
    case 'urgent':
      return { tone: 'error', label: 'Urgent' };
    case 'high':
      return { tone: 'warn', label: 'High' };
    case 'normal':
      return { tone: 'info', label: 'Normal' };
    case 'low':
      return { tone: 'idle', label: 'Low' };
    default: {
      const _exhaustive: never = priority;
      return _exhaustive;
    }
  }
}

export function NotificationCenter({
  state,
  notifications,
  endpoints = [],
  errorMessage,
  onRetry,
  onMarkRead,
  onOpenAction,
}: NotificationCenterProps) {
  return (
    <section
      aria-label="Notifications"
      data-testid="notifications-center"
      className="space-y-4"
    >
      <ScreenState
        state={state}
        emptyTitle="No notifications yet"
        emptyDescription="Alerts for your human-attended devices (iOS, macOS, Windows, Android, Web) appear here."
        errorMessage={errorMessage ?? 'Unable to load notifications.'}
        onRetry={onRetry}
        retryTestId="notifications-retry-btn"
      >
        <div className="space-y-3" data-testid="notifications-list">
          {notifications.map((notif) => {
            const badge = priorityBadge(notif.priority);
            const iconUrl = sanitizeMediaUrl(notif.icon_url);
            const imageUrl = sanitizeMediaUrl(notif.image_url);
            const actionUrl = sanitizeActionUrl(notif.action_url);
            const isRead = Boolean(notif.read_at);

            return (
              <Card
                key={notif.id}
                data-testid={`notification-card-${notif.id}`}
                data-read={isRead ? 'true' : 'false'}
              >
                <div className="flex items-start gap-3">
                  {iconUrl && (
                    <img
                      src={iconUrl}
                      alt=""
                      width={36}
                      height={36}
                      className="rounded"
                      data-testid={`notification-icon-${notif.id}`}
                    />
                  )}
                  <div className="flex-1 space-y-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <h3 className="m-0 text-base font-semibold">{notif.title}</h3>
                      <StatusPill tone={badge.tone} label={badge.label} />
                      <StatusPill
                        tone={isRead ? 'idle' : 'ok'}
                        label={isRead ? 'Read' : 'Unread'}
                      />
                      {notif.skipped_companion_count > 0 && (
                        <StatusPill
                          tone="idle"
                          label={`${notif.skipped_companion_count} companion skipped`}
                        />
                      )}
                    </div>
                    <p className="m-0 text-sm">{notif.body}</p>
                    {imageUrl && (
                      <img
                        src={imageUrl}
                        alt={notif.title}
                        className="max-h-48 rounded object-cover"
                        data-testid={`notification-image-${notif.id}`}
                      />
                    )}
                    <div className="flex flex-wrap items-center gap-2 pt-1">
                      {actionUrl && onOpenAction && (
                        <Button
                          type="button"
                          variant="primary"
                          data-testid={`notification-action-${notif.id}`}
                          onClick={() => onOpenAction(actionUrl, notif)}
                        >
                          Open action
                        </Button>
                      )}
                      {!isRead && onMarkRead && (
                        <Button
                          type="button"
                          variant="outline"
                          data-testid={`notification-mark-read-${notif.id}`}
                          onClick={() => onMarkRead(notif.id)}
                        >
                          Mark read
                        </Button>
                      )}
                    </div>
                  </div>
                </div>
              </Card>
            );
          })}
        </div>
      </ScreenState>

      {endpoints.length > 0 && (
        <Card data-testid="notification-endpoints-panel">
          <div className="space-y-2">
            <h4 className="m-0 text-sm font-semibold">Notification endpoints</h4>
            <ul className="m-0 list-none space-y-2 p-0">
              {endpoints.map((ep, idx) => {
                const human = isHumanNotificationEndpoint(ep.endpoint_kind);
                const eligible = human && ep.eligible_for_notifications;
                const key = ep.device_id ?? ep.push_token_id ?? `endpoint-${idx}`;
                return (
                  <li
                    key={key}
                    data-testid={`notification-endpoint-${key}`}
                    className="flex items-center justify-between gap-2 text-sm"
                  >
                    <span>
                      {ep.device_name ?? ep.endpoint_kind} ({ep.endpoint_kind})
                    </span>
                    <StatusPill
                      tone={eligible ? 'ok' : 'idle'}
                      label={
                        eligible
                          ? 'Eligible'
                          : ep.endpoint_kind === 'companion'
                            ? 'Excluded (companion)'
                            : 'Disabled'
                      }
                    />
                  </li>
                );
              })}
            </ul>
          </div>
        </Card>
      )}
    </section>
  );
}
