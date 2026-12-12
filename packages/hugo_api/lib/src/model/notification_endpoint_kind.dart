//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Target endpoint OS or role classification. Human-attended endpoints (`ios`, `macos`, `windows`, `android`, `web`) receive notifications; `companion` endpoints never do (CR-017, F33).
enum NotificationEndpointKind {
  @JsonValue(r'ios')
  NotificationEndpointKindIos(r'ios'),
  @JsonValue(r'macos')
  NotificationEndpointKindMacos(r'macos'),
  @JsonValue(r'windows')
  NotificationEndpointKindWindows(r'windows'),
  @JsonValue(r'android')
  NotificationEndpointKindAndroid(r'android'),
  @JsonValue(r'web')
  NotificationEndpointKindWeb(r'web'),
  @JsonValue(r'companion')
  NotificationEndpointKindCompanion(r'companion');

  const NotificationEndpointKind(this.value);

  final String value;

  @override
  String toString() => value;
}
