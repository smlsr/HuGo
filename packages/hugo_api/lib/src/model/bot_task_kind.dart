//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Source of a named task.
enum BotTaskKind {
  @JsonValue(r'run')
  run(r'run'),
  @JsonValue(r'routine')
  routine(r'routine'),
  @JsonValue(r'assignment')
  assignment(r'assignment');

  const BotTaskKind(this.value);

  final String value;

  @override
  String toString() => value;
}
