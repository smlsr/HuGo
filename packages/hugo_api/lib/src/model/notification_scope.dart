//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Delivery scope for a universal notification (CR-017, F33).
enum NotificationScope {
  @JsonValue(r'account')
  NotificationScopeAccount(r'account'),
  @JsonValue(r'device')
  NotificationScopeDevice(r'device');

  const NotificationScope(this.value);

  final String value;

  @override
  String toString() => value;
}
