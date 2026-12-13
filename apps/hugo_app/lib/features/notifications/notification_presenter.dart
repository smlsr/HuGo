import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:hugo_api/hugo_api.dart';

/// Returns true iff [kind] is a human-attended client endpoint (`ios`, `macos`,
/// `windows`, `android`, `web`). Headless `companion` endpoints always return
/// `false` and must never present notifications (`CAP-NOTIFY-UNIVERSAL`, F33).
bool isHumanNotificationEndpoint(NotificationEndpointKind kind) {
  switch (kind) {
    case NotificationEndpointKind.NotificationEndpointKindIos:
    case NotificationEndpointKind.NotificationEndpointKindMacos:
    case NotificationEndpointKind.NotificationEndpointKindWindows:
    case NotificationEndpointKind.NotificationEndpointKindAndroid:
    case NotificationEndpointKind.NotificationEndpointKindWeb:
      return true;
    case NotificationEndpointKind.NotificationEndpointKindCompanion:
      return false;
  }
}

/// Maps the current Flutter runtime platform to its canonical human
/// [NotificationEndpointKind].
NotificationEndpointKind detectHumanEndpointKind({
  TargetPlatform? platformOverride,
  bool? isWebOverride,
}) {
  if (isWebOverride ?? kIsWeb) {
    return NotificationEndpointKind.NotificationEndpointKindWeb;
  }
  switch (platformOverride ?? defaultTargetPlatform) {
    case TargetPlatform.iOS:
      return NotificationEndpointKind.NotificationEndpointKindIos;
    case TargetPlatform.macOS:
      return NotificationEndpointKind.NotificationEndpointKindMacos;
    case TargetPlatform.windows:
      return NotificationEndpointKind.NotificationEndpointKindWindows;
    case TargetPlatform.android:
      return NotificationEndpointKind.NotificationEndpointKindAndroid;
    case TargetPlatform.linux:
    case TargetPlatform.fuchsia:
      return NotificationEndpointKind.NotificationEndpointKindWeb;
  }
}

/// Validates an optional rich media URL (`icon_url` / `image_url`), permitting
/// strictly `https://` URLs with a non-empty host.
String? sanitizeNotificationMediaUrl(String? raw) {
  if (raw == null) return null;
  final trimmed = raw.trim();
  if (trimmed.isEmpty) return null;
  final uri = Uri.tryParse(trimmed);
  if (uri == null || uri.scheme.toLowerCase() != 'https' || uri.host.isEmpty) {
    return null;
  }
  return uri.toString();
}

/// Validates an optional `action_url`, permitting strictly `https://` or
/// `hugo://` deep links and blocking `javascript:` / `data:` URIs.
String? sanitizeNotificationActionUrl(String? raw) {
  if (raw == null) return null;
  final trimmed = raw.trim();
  if (trimmed.isEmpty) return null;
  final uri = Uri.tryParse(trimmed);
  if (uri == null) return null;
  final scheme = uri.scheme.toLowerCase();
  if (scheme == 'https' && uri.host.isNotEmpty) {
    return uri.toString();
  }
  if (scheme == 'hugo' && (uri.host.isNotEmpty || uri.path.isNotEmpty)) {
    return trimmed;
  }
  return null;
}

/// Sanitized rich notification payload passed to native platform presentation.
@immutable
class PresentedNotificationPayload {
  const PresentedNotificationPayload({
    required this.id,
    required this.title,
    required this.body,
    required this.priority,
    required this.endpointKind,
    this.iconUrl,
    this.imageUrl,
    this.actionUrl,
    this.category,
  });

  final String id;
  final String title;
  final String body;
  final NotificationPriority priority;
  final NotificationEndpointKind endpointKind;
  final String? iconUrl;
  final String? imageUrl;
  final String? actionUrl;
  final String? category;

  Map<String, Object?> toChannelMap() => <String, Object?>{
        'id': id,
        'title': title,
        'body': body,
        'priority': priority.value,
        'endpoint_kind': endpointKind.value,
        if (iconUrl != null) 'icon_url': iconUrl,
        if (imageUrl != null) 'image_url': imageUrl,
        if (actionUrl != null) 'action_url': actionUrl,
        if (category != null) 'category': category,
      };
}

/// Exception thrown if caller attempts to present a notification on a headless
/// `companion` endpoint.
class CompanionNotificationUnsupportedException implements Exception {
  const CompanionNotificationUnsupportedException();

  @override
  String toString() =>
      'CompanionNotificationUnsupportedException: companion endpoints cannot present notifications';
}

/// Port for presenting rich universal notifications on human-attended OS shells
/// (iOS, macOS, Windows, Android, Web).
abstract interface class NotificationPresenter {
  Future<PresentedNotificationPayload> present(
    NotificationMessage message, {
    required NotificationEndpointKind endpointKind,
  });
}

/// Production presenter bridging to the native OS notification host channel
/// (`ai.hugo.app/notifications`) for iOS, macOS, Windows, Android, and Web.
class PlatformNotificationPresenter implements NotificationPresenter {
  PlatformNotificationPresenter({
    this.channel = const MethodChannel('ai.hugo.app/notifications'),
  });

  final MethodChannel channel;

  @override
  Future<PresentedNotificationPayload> present(
    NotificationMessage message, {
    required NotificationEndpointKind endpointKind,
  }) async {
    if (!isHumanNotificationEndpoint(endpointKind)) {
      throw const CompanionNotificationUnsupportedException();
    }
    final payload = PresentedNotificationPayload(
      id: message.id,
      title: message.title.trim(),
      body: message.body.trim(),
      priority: message.priority,
      endpointKind: endpointKind,
      iconUrl: sanitizeNotificationMediaUrl(message.iconUrl),
      imageUrl: sanitizeNotificationMediaUrl(message.imageUrl),
      actionUrl: sanitizeNotificationActionUrl(message.actionUrl),
      category: message.category,
    );
    await channel.invokeMethod<void>('present', payload.toChannelMap());
    return payload;
  }
}

/// In-memory recording [NotificationPresenter] fake used in tests.
class RecordingNotificationPresenter implements NotificationPresenter {
  final List<PresentedNotificationPayload> presented =
      <PresentedNotificationPayload>[];

  @override
  Future<PresentedNotificationPayload> present(
    NotificationMessage message, {
    required NotificationEndpointKind endpointKind,
  }) async {
    if (!isHumanNotificationEndpoint(endpointKind)) {
      throw const CompanionNotificationUnsupportedException();
    }
    final payload = PresentedNotificationPayload(
      id: message.id,
      title: message.title.trim(),
      body: message.body.trim(),
      priority: message.priority,
      endpointKind: endpointKind,
      iconUrl: sanitizeNotificationMediaUrl(message.iconUrl),
      imageUrl: sanitizeNotificationMediaUrl(message.imageUrl),
      actionUrl: sanitizeNotificationActionUrl(message.actionUrl),
      category: message.category,
    );
    presented.add(payload);
    return payload;
  }
}
