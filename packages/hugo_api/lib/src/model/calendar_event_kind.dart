//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Timeline item kind. `routine_fire`, `check_back` and `assignment_deadline` are projected (read-only).
enum CalendarEventKind {
  @JsonValue(r'event')
  event(r'event'),
  @JsonValue(r'milestone')
  milestone(r'milestone'),
  @JsonValue(r'deadline')
  deadline(r'deadline'),
  @JsonValue(r'reminder')
  reminder(r'reminder'),
  @JsonValue(r'block')
  block(r'block'),
  @JsonValue(r'routine_fire')
  routineFire(r'routine_fire'),
  @JsonValue(r'check_back')
  checkBack(r'check_back'),
  @JsonValue(r'assignment_deadline')
  assignmentDeadline(r'assignment_deadline');

  const CalendarEventKind(this.value);

  final String value;

  @override
  String toString() => value;
}
