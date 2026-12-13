import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_attention/hugo_attention.dart';

import '../../data/repos/approval_repository.dart';
import '../../data/repos/resource_repositories.dart';
import '../build_info.dart';

/// Canonical push notification categories emitted by `internal/cloud/push`.
abstract final class HugoPushCategory {
  static const String approvalRequested = 'approval.requested';
  static const String approvalAnswered = 'approval.answered';
  static const String questionAsked = 'question.asked';
  static const String runFinished = 'run.finished';
  static const String mfaQuickEntry = 'mfa.quick_entry';
  static const String forceUpdate = 'force_update';
}

/// Canonical action identifiers attached to actionable approval notifications.
abstract final class HugoPushActionId {
  static const String allowOnce = 'allow_once';
  static const String deny = 'deny';
  static const String openMfa = 'open_mfa';
  static const String openUpdate = 'open_update';
}

/// Returns true iff [kind] is a human-attended notification endpoint per CR-017/F33.
bool isHumanAttendedEndpoint(NotificationEndpointKind kind) {
  return switch (kind) {
    NotificationEndpointKind.NotificationEndpointKindIos ||
    NotificationEndpointKind.NotificationEndpointKindMacos ||
    NotificationEndpointKind.NotificationEndpointKindWindows ||
    NotificationEndpointKind.NotificationEndpointKindAndroid ||
    NotificationEndpointKind.NotificationEndpointKindWeb => true,
    NotificationEndpointKind.NotificationEndpointKindCompanion => false,
  };
}

/// Sanitizes rich notification media URLs (`icon_url`, `image_url`), accepting
/// only well-formed `https://` URLs with a non-empty host.
String? sanitizePushMediaUrl(String? raw) {
  if (raw == null) return null;
  final trimmed = raw.trim();
  if (trimmed.isEmpty) return null;
  final uri = Uri.tryParse(trimmed);
  if (uri == null || uri.scheme.toLowerCase() != 'https' || uri.host.isEmpty) {
    return null;
  }
  return uri.toString();
}

/// Sanitizes a push `action_url` or `deep_link`, permitting `hugo://`,
/// `https://`, or an internal app-relative `/...` route.
String? sanitizePushActionUrl(String? raw) {
  if (raw == null) return null;
  final trimmed = raw.trim();
  if (trimmed.isEmpty) return null;
  if (trimmed.startsWith('/') && !trimmed.startsWith('//') && !trimmed.contains('..')) {
    return trimmed;
  }
  final uri = Uri.tryParse(trimmed);
  if (uri == null) return null;
  final scheme = uri.scheme.toLowerCase();
  if (scheme == 'hugo' || (scheme == 'https' && uri.host.isNotEmpty)) {
    return uri.toString();
  }
  return null;
}

/// Parsed incoming push payload supporting APNs, FCM, and Web Push envelopes
/// plus CR-017 rich content fields (`icon_url`, `image_url`, `action_url`,
/// `metadata`, `priority`, `notification_id`) and CR-009 MFA / force-update metadata.
@immutable
class HugoPushPayload {
  const HugoPushPayload({
    required this.category,
    required this.title,
    required this.body,
    this.notificationId,
    this.approvalId,
    this.challengeId,
    this.botId,
    this.conversationId,
    this.runId,
    this.deepLink,
    this.actionUrl,
    this.iconUrl,
    this.imageUrl,
    this.priority = 'normal',
    this.badgeCount,
    this.forceUpdate = false,
    this.minSupportedVersion,
    this.updateUrl,
    this.metadata = const <String, String>{},
  });

  factory HugoPushPayload.fromMap(Map<String, Object?> raw) {
    final nestedData = raw['data'] is Map
        ? Map<String, Object?>.from(raw['data']! as Map)
        : raw;

    String? str(String key) {
      final v = nestedData[key] ?? raw[key];
      if (v is String && v.trim().isNotEmpty) return v.trim();
      return null;
    }

    int? parseInt(String key) {
      final v = nestedData[key] ?? raw[key];
      if (v is int) return v;
      if (v is String) return int.tryParse(v.trim());
      return null;
    }

    final metadata = <String, String>{};
    nestedData.forEach((key, value) {
      if (key.startsWith('meta.') && value is String) {
        final k = key.substring(5).trim();
        final lower = k.toLowerCase();
        if (k.isNotEmpty &&
            !lower.contains('secret') &&
            !lower.contains('token') &&
            !lower.contains('password') &&
            !lower.contains('otp')) {
          metadata[k] = value.trim();
        }
      }
    });

    final category = str('category') ?? HugoPushCategory.runFinished;
    final forceFlag = (str('force_update') ?? '').toLowerCase() == 'true' ||
        category == HugoPushCategory.forceUpdate;

    return HugoPushPayload(
      category: category,
      title: str('title') ?? 'HUGO',
      body: str('body') ?? '',
      notificationId: str('notification_id'),
      approvalId: str('approval_id'),
      challengeId: str('challenge_id'),
      botId: str('bot_id'),
      conversationId: str('conversation_id'),
      runId: str('run_id'),
      deepLink: sanitizePushActionUrl(str('deep_link')),
      actionUrl: sanitizePushActionUrl(str('action_url')),
      iconUrl: sanitizePushMediaUrl(str('icon_url')),
      imageUrl: sanitizePushMediaUrl(str('image_url')),
      priority: str('priority') ?? (forceFlag ? 'urgent' : 'normal'),
      badgeCount: parseInt('badge_count') ?? parseInt('attention_count'),
      forceUpdate: forceFlag,
      minSupportedVersion: str('min_supported_version'),
      updateUrl: sanitizePushMediaUrl(str('update_url')),
      metadata: Map<String, String>.unmodifiable(metadata),
    );
  }

  final String category;
  final String title;
  final String body;
  final String? notificationId;
  final String? approvalId;
  final String? challengeId;
  final String? botId;
  final String? conversationId;
  final String? runId;
  final String? deepLink;
  final String? actionUrl;
  final String? iconUrl;
  final String? imageUrl;
  final String priority;
  final int? badgeCount;
  final bool forceUpdate;
  final String? minSupportedVersion;
  final String? updateUrl;
  final Map<String, String> metadata;

  /// Resolves the in-app GoRouter route for tapping this notification.
  String resolveAppRoute() {
    final candidate = deepLink ?? actionUrl;
    if (candidate != null) {
      if (candidate.startsWith('/')) {
        return candidate;
      }
      final uri = Uri.tryParse(candidate);
      if (uri != null && uri.scheme.toLowerCase() == 'hugo') {
        final segments = <String>[
          if (uri.host.isNotEmpty) uri.host,
          ...uri.pathSegments.where((s) => s.isNotEmpty),
        ];
        if (segments.isNotEmpty && !segments.contains('..')) {
          final base = '/${segments.join('/')}';
          return uri.fragment.isNotEmpty ? '$base#${uri.fragment}' : base;
        }
      }
    }

    if (category == HugoPushCategory.approvalRequested ||
        category == HugoPushCategory.approvalAnswered) {
      return approvalId != null ? '/approvals/$approvalId' : '/approvals';
    }
    if (category == HugoPushCategory.mfaQuickEntry &&
        botId != null &&
        conversationId != null) {
      final frag = challengeId != null ? '#mfa-$challengeId' : '#mfa';
      return '/bots/$botId/c/$conversationId$frag';
    }
    if (botId != null && conversationId != null) {
      return '/bots/$botId/c/$conversationId';
    }
    if (botId != null) {
      return '/bots/$botId';
    }
    return '/approvals';
  }
}

/// Directive emitted when a high-priority `force_update` push arrives.
@immutable
class ForceUpdateDirective {
  const ForceUpdateDirective({
    required this.minSupportedVersion,
    this.updateUrl,
    this.message,
  });

  final String minSupportedVersion;
  final String? updateUrl;
  final String? message;
}

/// OS push bridge abstraction (APNs on iOS/macOS, FCM on Android, Web Push on web).
abstract interface class HugoPushPlatformAdapter {
  Future<String?> requestPermissionAndGetToken();
  Future<void> setAppBadgeCount(int count, {String? accessibleLabel});
}

/// MethodChannel implementation backed by native iOS/Android/macOS code.
class MethodChannelHugoPushAdapter implements HugoPushPlatformAdapter {
  MethodChannelHugoPushAdapter({MethodChannel? channel})
      : _channel = channel ?? const MethodChannel('ai.hugo.app/push');

  final MethodChannel _channel;

  @override
  Future<String?> requestPermissionAndGetToken() async {
    return _channel.invokeMethod<String>('requestPermissionAndGetToken');
  }

  @override
  Future<void> setAppBadgeCount(int count, {String? accessibleLabel}) async {
    await _channel.invokeMethod<void>('setAppBadgeCount', <String, Object?>{
      'count': count < 0 ? 0 : count,
      'accessible_label': ?accessibleLabel,
    });
  }
}

/// Deterministic in-memory adapter for unit and widget tests.
class FakeHugoPushAdapter implements HugoPushPlatformAdapter {
  FakeHugoPushAdapter({this.tokenToIssue});

  String? tokenToIssue;
  int lastBadgeCount = 0;
  String? lastBadgeAccessibleLabel;
  int permissionRequests = 0;

  @override
  Future<String?> requestPermissionAndGetToken() async {
    permissionRequests += 1;
    return tokenToIssue;
  }

  @override
  Future<void> setAppBadgeCount(int count, {String? accessibleLabel}) async {
    lastBadgeCount = count < 0 ? 0 : count;
    lastBadgeAccessibleLabel = accessibleLabel;
  }
}

/// Callback signature for registering/deleting push tokens with the backend.
typedef RegisterPushTokenFn = Future<PushToken> Function(
  RegisterPushTokenRequest request, {
  String? idempotencyKey,
});
typedef DeletePushTokenFn = Future<void> Function(
  String tokenId, {
  String? idempotencyKey,
});
typedef AnswerApprovalFromPushFn = Future<void> Function(
  String approvalId,
  String decision, {
  required String idempotencyKey,
  String? answeringDeviceId,
});

/// Coordinates device push registration, CR-017 human-endpoint validation,
/// actionable approval replies, deep-link routing, MFA quick-entry routing,
/// force-update directives, and attention-state badge sync.
class HugoPushClientController {
  HugoPushClientController({
    required this.adapter,
    required this.platform,
    required this.endpointKind,
    required this.registerTokenFn,
    required this.deleteTokenFn,
    required this.answerApprovalFn,
    required this.onNavigate,
    this.onForceUpdate,
    this.deviceId,
    this.deviceName,
    UiBuildInfo? buildInfo,
  }) : buildInfo = buildInfo ?? UiBuildInfo.fromEnvironment();

  factory HugoPushClientController.withRepositories({
    required HugoPushPlatformAdapter adapter,
    required String platform,
    required NotificationEndpointKind endpointKind,
    required PushRepository pushRepository,
    required ApprovalRepository approvalRepository,
    required void Function(String route) onNavigate,
    void Function(ForceUpdateDirective directive)? onForceUpdate,
    String? deviceId,
    String? deviceName,
    UiBuildInfo? buildInfo,
  }) {
    return HugoPushClientController(
      adapter: adapter,
      platform: platform,
      endpointKind: endpointKind,
      deviceId: deviceId,
      deviceName: deviceName,
      buildInfo: buildInfo,
      onNavigate: onNavigate,
      onForceUpdate: onForceUpdate,
      registerTokenFn: (req, {idempotencyKey}) => pushRepository.registerPushToken(
        Map<String, Object?>.from(req.toJson()),
        idempotencyKey: idempotencyKey,
      ),
      deleteTokenFn: (tokenId, {idempotencyKey}) =>
          pushRepository.deletePushToken(tokenId, idempotencyKey: idempotencyKey),
      answerApprovalFn: (
        approvalId,
        decision, {
        required idempotencyKey,
        answeringDeviceId,
      }) async {
        await approvalRepository.answerApproval(
          approvalId,
          <String, Object?>{
            'decision': decision,
            if (answeringDeviceId != null && answeringDeviceId.isNotEmpty)
              'answering_device_id': answeringDeviceId,
          },
          idempotencyKey: idempotencyKey,
        );
      },
    );
  }

  final HugoPushPlatformAdapter adapter;
  final String platform;
  final NotificationEndpointKind endpointKind;
  final RegisterPushTokenFn registerTokenFn;
  final DeletePushTokenFn deleteTokenFn;
  final AnswerApprovalFromPushFn answerApprovalFn;
  final void Function(String route) onNavigate;
  final void Function(ForceUpdateDirective directive)? onForceUpdate;
  final String? deviceId;
  final String? deviceName;
  final UiBuildInfo buildInfo;

  String? _registeredTokenId;
  String? get registeredTokenId => _registeredTokenId;

  /// Requests OS notification permission and registers the device push token
  /// with `POST /api/v1/push/tokens`. Rejects non-human-attended `companion`
  /// endpoints per CR-017/F33 without ever transmitting a token.
  Future<PushToken?> registerDevice({String? idempotencyKey}) async {
    if (!isHumanAttendedEndpoint(endpointKind)) {
      throw StateError(
        'Companion endpoints cannot register for human push notifications (CR-017)',
      );
    }
    final rawToken = (await adapter.requestPermissionAndGetToken())?.trim();
    if (rawToken == null || rawToken.isEmpty) {
      return null;
    }

    final req = RegisterPushTokenRequest(
      platform: platform,
      token: rawToken,
      deviceId: deviceId,
      endpointKind: endpointKind,
      deviceName: deviceName,
      appVersion: buildInfo.version,
    );
    final saved = await registerTokenFn(req, idempotencyKey: idempotencyKey);
    _registeredTokenId = saved.id;
    return saved;
  }

  /// Unregisters the active push token on logout and clears the OS app badge.
  Future<void> unregisterOnLogout({String? idempotencyKey}) async {
    final tokenId = _registeredTokenId;
    _registeredTokenId = null;
    await adapter.setAppBadgeCount(0, accessibleLabel: 'Ready');
    if (tokenId != null && tokenId.isNotEmpty) {
      await deleteTokenFn(tokenId, idempotencyKey: idempotencyKey);
    }
  }

  /// Syncs the OS app badge count from the shared [AttentionSnapshot] (`D-052`).
  Future<void> syncAttentionBadge(AttentionSnapshot snapshot) async {
    await adapter.setAppBadgeCount(
      snapshot.badgeCount,
      accessibleLabel: snapshot.accessibleLabel,
    );
  }

  /// Handles tapping a notification body (or opening from terminated state).
  Future<void> handleNotificationOpen(Map<String, Object?> rawPayload) async {
    final payload = HugoPushPayload.fromMap(rawPayload);
    if (payload.badgeCount != null) {
      await adapter.setAppBadgeCount(
        payload.badgeCount!,
        accessibleLabel: payload.badgeCount! > 0
            ? 'Needs your input (${payload.badgeCount})'
            : 'Ready',
      );
    }
    if (payload.forceUpdate) {
      onForceUpdate?.call(
        ForceUpdateDirective(
          minSupportedVersion: payload.minSupportedVersion ?? '',
          updateUrl: payload.updateUrl,
          message: payload.body,
        ),
      );
      return;
    }
    onNavigate(payload.resolveAppRoute());
  }

  /// Handles an actionable OS notification button (`allow_once` or `deny`) on
  /// `approval.requested`, sending the answer with a deterministic
  /// `Idempotency-Key` and `answering_device_id`.
  Future<bool> handleNotificationAction({
    required String actionId,
    required Map<String, Object?> rawPayload,
  }) async {
    final payload = HugoPushPayload.fromMap(rawPayload);
    if (payload.forceUpdate || actionId == HugoPushActionId.openUpdate) {
      onForceUpdate?.call(
        ForceUpdateDirective(
          minSupportedVersion: payload.minSupportedVersion ?? '',
          updateUrl: payload.updateUrl,
          message: payload.body,
        ),
      );
      return true;
    }

    if (actionId == HugoPushActionId.allowOnce ||
        actionId == HugoPushActionId.deny) {
      final approvalId = payload.approvalId;
      if (approvalId == null || approvalId.isEmpty) {
        return false;
      }
      final idemKey = 'push-ans:$approvalId:$actionId';
      await answerApprovalFn(
        approvalId,
        actionId,
        idempotencyKey: idemKey,
        answeringDeviceId: deviceId,
      );
      return true;
    }

    onNavigate(payload.resolveAppRoute());
    return true;
  }
}
