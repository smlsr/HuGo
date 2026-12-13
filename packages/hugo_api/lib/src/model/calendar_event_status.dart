//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Entry status.
enum CalendarEventStatus {
  @JsonValue(r'scheduled')
  scheduled(r'scheduled'),
  @JsonValue(r'done')
  done(r'done'),
  @JsonValue(r'cancelled')
  cancelled(r'cancelled');

  const CalendarEventStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
