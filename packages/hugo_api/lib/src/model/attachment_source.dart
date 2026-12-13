//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Where the attachment came from.
enum AttachmentSource {
  @JsonValue(r'user')
  user(r'user'),
  @JsonValue(r'tool')
  tool(r'tool'),
  @JsonValue(r'routine_context')
  routineContext(r'routine_context'),
  @JsonValue(r'routine_output')
  routineOutput(r'routine_output'),
  @JsonValue(r'a2a')
  a2a(r'a2a'),
  @JsonValue(r'board')
  board(r'board'),
  @JsonValue(r'direct_message')
  directMessage(r'direct_message'),
  @JsonValue(r'transfer')
  transfer(r'transfer');

  const AttachmentSource(this.value);

  final String value;

  @override
  String toString() => value;
}
