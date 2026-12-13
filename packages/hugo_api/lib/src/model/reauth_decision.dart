//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Human owner decision on a pending companion or subagent re-authorization request.
enum ReauthDecision {
  @JsonValue(r'approve')
  ReauthDecisionApprove(r'approve'),
  @JsonValue(r'deny')
  ReauthDecisionDeny(r'deny');

  const ReauthDecision(this.value);

  final String value;

  @override
  String toString() => value;
}
