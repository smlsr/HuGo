import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import '../../app/router.dart';
import '../../data/repos/approval_repository.dart';
import '../push/push.dart';
import 'links.dart';

/// Actionable desktop OS notification button definition.
@immutable
class HugoDesktopNotificationAction {
  const HugoDesktopNotificationAction({
    required this.id,
    required this.label,
    this.destructive = false,
  });

  final String id;
  final String label;
  final bool destructive;

  Map<String, Object?> toJson() => <String, Object?>{
    'id': id,
    'label': label,
    'destructive': destructive,
  };
}

/// Outbound desktop OS notification request carrying CR-017 rich fields
/// (`icon_url`, `image_url`, `metadata`) plus actionable buttons.
@immutable
class HugoDesktopNotificationRequest {
  const HugoDesktopNotificationRequest({
    required this.id,
    required this.category,
    required this.title,
    required this.body,
    this.approvalId,
    this.deepLink,
    this.iconUrl,
    this.imageUrl,
    this.metadata = const <String, String>{},
    this.actions = const <HugoDesktopNotificationAction>[],
  });

  final String id;
  final String category;
  final String title;
  final String body;
  final String? approvalId;
  final String? deepLink;
  final String? iconUrl;
  final String? imageUrl;
  final Map<String, String> metadata;
  final List<HugoDesktopNotificationAction> actions;

  Map<String, Object?> toJson() => <String, Object?>{
    'id': id,
    'category': category,
    'title': title,
    'body': body,
    if (approvalId != null) 'approval_id': approvalId,
    if (deepLink != null) 'deep_link': deepLink,
    if (iconUrl != null) 'icon_url': iconUrl,
    if (imageUrl != null) 'image_url': imageUrl,
    if (metadata.isNotEmpty) 'metadata': metadata,
    'actions': actions.map((a) => a.toJson()).toList(),
  };
}

/// Platform adapter for macOS UNUserNotificationCenter, Windows Toast,
/// and Linux org.freedesktop.Notifications.
abstract interface class HugoDesktopNotificationAdapter {
  Future<void> showNotification(HugoDesktopNotificationRequest request);
  Future<void> dismissNotification(String id);
}

/// MethodChannel desktop notifications bridge.
class MethodChannelHugoDesktopNotificationAdapter
    implements HugoDesktopNotificationAdapter {
  MethodChannelHugoDesktopNotificationAdapter({MethodChannel? channel})
      : _channel = channel ??
            const MethodChannel('ai.hugo.app/desktop_notifications');

  final MethodChannel _channel;

  @override
  Future<void> showNotification(HugoDesktopNotificationRequest request) async {
    await _channel.invokeMethod<void>('showNotification', request.toJson());
  }

  @override
  Future<void> dismissNotification(String id) async {
    await _channel.invokeMethod<void>('dismissNotification', <String, Object?>{
      'id': id,
    });
  }
}

/// Deterministic in-memory desktop notification adapter for tests.
class FakeHugoDesktopNotificationAdapter
    implements HugoDesktopNotificationAdapter {
  final List<HugoDesktopNotificationRequest> shown =
      <HugoDesktopNotificationRequest>[];
  final List<String> dismissed = <String>[];

  @override
  Future<void> showNotification(HugoDesktopNotificationRequest request) async {
    shown.add(request);
  }

  @override
  Future<void> dismissNotification(String id) async {
    dismissed.add(id);
  }
}

/// Callback that answers an approval via the generated OpenAPI client.
typedef DesktopAnswerApprovalFn = Future<void> Function(
  String approvalId,
  String decision, {
  required String idempotencyKey,
  String? answeringDeviceId,
});

/// Presents actionable desktop approval notifications (`Allow` -> `allow_once`,
/// `Deny` -> `deny`) and routes OS action callbacks straight to the approval API
/// with an `Idempotency-Key`.
class HugoDesktopNotificationsController {
  HugoDesktopNotificationsController({
    required this.adapter,
    required this.answerApprovalFn,
    required this.onNavigate,
    this.deviceId,
  });

  factory HugoDesktopNotificationsController.withRepository({
    required HugoDesktopNotificationAdapter adapter,
    required ApprovalRepository approvalRepository,
    required void Function(String route) onNavigate,
    String? deviceId,
  }) {
    return HugoDesktopNotificationsController(
      adapter: adapter,
      onNavigate: onNavigate,
      deviceId: deviceId,
      answerApprovalFn: (
        approvalId,
        decision, {
        required idempotencyKey,
        answeringDeviceId,
      }) async {
        await approvalRepository.answerApproval(
          approvalId,
          <String, Object?>{
            'answer': decision,
            if (answeringDeviceId != null && answeringDeviceId.isNotEmpty)
              'answering_device_id': answeringDeviceId,
          },
          idempotencyKey: idempotencyKey,
        );
      },
    );
  }

  final HugoDesktopNotificationAdapter adapter;
  final DesktopAnswerApprovalFn answerApprovalFn;
  final void Function(String route) onNavigate;
  final String? deviceId;

  final Map<String, HugoDesktopNotificationRequest> _active =
      <String, HugoDesktopNotificationRequest>{};

  /// Shows an actionable OS desktop notification for a pending approval.
  Future<void> presentApprovalRequest({
    required String approvalId,
    required String botName,
    required String summary,
    String? iconUrl,
    String? imageUrl,
    Map<String, String> metadata = const <String, String>{},
  }) async {
    final req = HugoDesktopNotificationRequest(
      id: 'approval:$approvalId',
      category: HugoPushCategory.approvalRequested,
      title: 'Approval needed — $botName',
      body: summary,
      approvalId: approvalId,
      deepLink: 'hugo://approvals/$approvalId',
      iconUrl: sanitizePushMediaUrl(iconUrl),
      imageUrl: sanitizePushMediaUrl(imageUrl),
      metadata: Map<String, String>.unmodifiable(metadata),
      actions: const <HugoDesktopNotificationAction>[
        HugoDesktopNotificationAction(
          id: HugoPushActionId.allowOnce,
          label: 'Allow',
        ),
        HugoDesktopNotificationAction(
          id: HugoPushActionId.deny,
          label: 'Deny',
          destructive: true,
        ),
      ],
    );
    _active[req.id] = req;
    await adapter.showNotification(req);
  }

  /// Dismisses a desktop approval notification once answered on another device.
  Future<void> dismissApproval(String approvalId) async {
    final id = 'approval:$approvalId';
    _active.remove(id);
    await adapter.dismissNotification(id);
  }

  /// Handles an OS button click (`allow_once` / `deny`) or body click (`open`).
  Future<bool> handleAction({
    required String notificationId,
    required String actionId,
    String? approvalIdOverride,
  }) async {
    final existing = _active[notificationId];
    final approvalId = approvalIdOverride ??
        existing?.approvalId ??
        (notificationId.startsWith('approval:')
            ? notificationId.substring('approval:'.length)
            : null);

    if (actionId == HugoPushActionId.allowOnce ||
        actionId == HugoPushActionId.deny) {
      if (approvalId == null || approvalId.isEmpty) {
        return false;
      }
      final idemKey = 'desktop-notif:$approvalId:$actionId';
      await answerApprovalFn(
        approvalId,
        actionId,
        idempotencyKey: idemKey,
        answeringDeviceId: deviceId,
      );
      _active.remove(notificationId);
      await adapter.dismissNotification(notificationId);
      return true;
    }

    final route = (approvalId != null && isSafeRouteSegment(approvalId))
        ? '${HugoRoutes.approvals}?approval_id=${Uri.encodeQueryComponent(approvalId)}'
        : HugoRoutes.approvals;
    onNavigate(route);
    return true;
  }
}
