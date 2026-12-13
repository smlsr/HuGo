//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Run scenario.
enum PromptScenario {
  @JsonValue(r'chat')
  chat(r'chat'),
  @JsonValue(r'channel')
  channel(r'channel'),
  @JsonValue(r'board')
  board(r'board'),
  @JsonValue(r'direct_message')
  directMessage(r'direct_message'),
  @JsonValue(r'routine')
  routine(r'routine'),
  @JsonValue(r'check_back')
  checkBack(r'check_back'),
  @JsonValue(r'webhook')
  webhook(r'webhook'),
  @JsonValue(r'assignment')
  assignment(r'assignment');

  const PromptScenario(this.value);

  final String value;

  @override
  String toString() => value;
}
