//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// DM status.
enum DirectMessageStatus {
  @JsonValue(r'pending')
  pending(r'pending'),
  @JsonValue(r'open')
  open(r'open'),
  @JsonValue(r'paused')
  paused(r'paused'),
  @JsonValue(r'closed')
  closed(r'closed'),
  @JsonValue(r'refused')
  refused(r'refused');

  const DirectMessageStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
