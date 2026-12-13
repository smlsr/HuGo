//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Origin. `mcp` mirrors are read-only and untrusted.
enum CalendarEventSource {
  @JsonValue(r'native')
  native_(r'native'),
  @JsonValue(r'routine')
  routine(r'routine'),
  @JsonValue(r'assignment')
  assignment(r'assignment'),
  @JsonValue(r'mcp')
  mcp(r'mcp');

  const CalendarEventSource(this.value);

  final String value;

  @override
  String toString() => value;
}
