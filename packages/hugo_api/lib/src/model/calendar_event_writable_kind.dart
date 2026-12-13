//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Native writable calendar entry kind (excludes read-only projected `routine_fire`, `check_back`, and `assignment_deadline`).
enum CalendarEventWritableKind {
  @JsonValue(r'event')
  event(r'event'),
  @JsonValue(r'milestone')
  milestone(r'milestone'),
  @JsonValue(r'deadline')
  deadline(r'deadline'),
  @JsonValue(r'reminder')
  reminder(r'reminder'),
  @JsonValue(r'block')
  block(r'block');

  const CalendarEventWritableKind(this.value);

  final String value;

  @override
  String toString() => value;
}
