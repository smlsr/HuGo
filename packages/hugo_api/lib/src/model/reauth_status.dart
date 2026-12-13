//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Lifecycle status of a headless companion or subagent re-authorization request (CR-017, F31).
enum ReauthStatus {
  @JsonValue(r'pending')
  ReauthStatusPending(r'pending'),
  @JsonValue(r'approved')
  ReauthStatusApproved(r'approved'),
  @JsonValue(r'denied')
  ReauthStatusDenied(r'denied'),
  @JsonValue(r'expired')
  ReauthStatusExpired(r'expired'),
  @JsonValue(r'consumed')
  ReauthStatusConsumed(r'consumed');

  const ReauthStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
