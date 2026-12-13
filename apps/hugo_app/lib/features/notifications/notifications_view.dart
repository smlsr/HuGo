import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/features/notifications/notification_presenter.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// Five-state rich notification inbox and registered human/companion endpoint
/// eligibility panel (`CAP-NOTIFY-UNIVERSAL`, CR-017, F33).
class NotificationsView extends StatelessWidget {
  const NotificationsView({
    super.key,
    required this.status,
    required this.notifications,
    this.endpoints = const <NotificationEndpoint>[],
    this.errorMessage = 'Unable to load notifications.',
    this.onRetry,
    this.onMarkRead,
    this.onOpenAction,
  });

  final HugoScreenStatus status;
  final List<NotificationMessage> notifications;
  final List<NotificationEndpoint> endpoints;
  final String errorMessage;
  final VoidCallback? onRetry;
  final void Function(String notificationId)? onMarkRead;
  final void Function(String actionUrl, NotificationMessage message)?
      onOpenAction;

  HugoStatusKind _priorityKind(NotificationPriority priority) {
    switch (priority) {
      case NotificationPriority.NotificationPriorityUrgent:
        return HugoStatusKind.error;
      case NotificationPriority.NotificationPriorityHigh:
        return HugoStatusKind.warn;
      case NotificationPriority.NotificationPriorityNormal:
        return HugoStatusKind.info;
      case NotificationPriority.NotificationPriorityLow:
        return HugoStatusKind.idle;
    }
  }

  String _priorityLabel(NotificationPriority priority) {
    switch (priority) {
      case NotificationPriority.NotificationPriorityUrgent:
        return 'Urgent';
      case NotificationPriority.NotificationPriorityHigh:
        return 'High';
      case NotificationPriority.NotificationPriorityNormal:
        return 'Normal';
      case NotificationPriority.NotificationPriorityLow:
        return 'Low';
    }
  }

  @override
  Widget build(BuildContext context) {
    return HugoScreenStateView(
      status: status,
      title: 'Notifications',
      emptyMessage: 'No notifications yet.',
      errorMessage: errorMessage,
      onRetry: onRetry,
      animateSkeleton: false,
      readyChild: SingleChildScrollView(
        key: const Key('notifications-ready-view'),
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: <Widget>[
            for (final notif in notifications) ...<Widget>[
              Card(
                key: Key('notification-card-${notif.id}'),
                child: Padding(
                  padding: const EdgeInsets.all(12),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Wrap(
                        spacing: 8,
                        runSpacing: 6,
                        crossAxisAlignment: WrapCrossAlignment.center,
                        children: <Widget>[
                          Text(
                            notif.title,
                            style: Theme.of(context).textTheme.titleMedium,
                          ),
                          HugoStatusPill(
                            kind: _priorityKind(notif.priority),
                            label: _priorityLabel(notif.priority),
                          ),
                          HugoStatusPill(
                            kind: notif.readAt == null
                                ? HugoStatusKind.ok
                                : HugoStatusKind.idle,
                            label: notif.readAt == null ? 'Unread' : 'Read',
                          ),
                          if (notif.skippedCompanionCount > 0)
                            HugoStatusPill(
                              kind: HugoStatusKind.idle,
                              label:
                                  '${notif.skippedCompanionCount} companion skipped',
                            ),
                        ],
                      ),
                      const SizedBox(height: 8),
                      Text(notif.body),
                      const SizedBox(height: 8),
                      Wrap(
                        spacing: 8,
                        children: <Widget>[
                          if (sanitizeNotificationActionUrl(notif.actionUrl) !=
                                  null &&
                              onOpenAction != null)
                            FilledButton(
                              key: Key('notification-action-${notif.id}'),
                              onPressed: () {
                                final safe = sanitizeNotificationActionUrl(
                                  notif.actionUrl,
                                );
                                if (safe != null) {
                                  onOpenAction!(safe, notif);
                                }
                              },
                              child: const Text('Open action'),
                            ),
                          if (notif.readAt == null && onMarkRead != null)
                            OutlinedButton(
                              key: Key('notification-mark-read-${notif.id}'),
                              onPressed: () => onMarkRead!(notif.id),
                              child: const Text('Mark read'),
                            ),
                        ],
                      ),
                    ],
                  ),
                ),
              ),
              const SizedBox(height: 12),
            ],
            if (endpoints.isNotEmpty) ...<Widget>[
              Card(
                key: const Key('notification-endpoints-panel'),
                child: Padding(
                  padding: const EdgeInsets.all(12),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: <Widget>[
                      Text(
                        'Notification endpoints',
                        style: Theme.of(context).textTheme.titleSmall,
                      ),
                      const SizedBox(height: 8),
                      for (final ep in endpoints)
                        Padding(
                          padding: const EdgeInsets.symmetric(vertical: 4),
                          child: Row(
                            mainAxisAlignment: MainAxisAlignment.spaceBetween,
                            children: <Widget>[
                              Text(
                                '${ep.deviceName ?? ep.endpointKind.value} (${ep.endpointKind.value})',
                              ),
                              HugoStatusPill(
                                kind: (isHumanNotificationEndpoint(
                                          ep.endpointKind,
                                        ) &&
                                        ep.eligibleForNotifications)
                                    ? HugoStatusKind.ok
                                    : HugoStatusKind.idle,
                                label: (isHumanNotificationEndpoint(
                                          ep.endpointKind,
                                        ) &&
                                        ep.eligibleForNotifications)
                                    ? 'Eligible'
                                    : (ep.endpointKind ==
                                            NotificationEndpointKind
                                                .NotificationEndpointKindCompanion
                                        ? 'Excluded (companion)'
                                        : 'Disabled'),
                              ),
                            ],
                          ),
                        ),
                    ],
                  ),
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
