//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Override level, lowest precedence first.
enum PromptScopeKind {
  @JsonValue(r'platform')
  platform(r'platform'),
  @JsonValue(r'account')
  account(r'account'),
  @JsonValue(r'bot')
  bot(r'bot'),
  @JsonValue(r'channel')
  channel(r'channel'),
  @JsonValue(r'board')
  board(r'board'),
  @JsonValue(r'routine')
  routine(r'routine'),
  @JsonValue(r'task')
  task(r'task');

  const PromptScopeKind(this.value);

  final String value;

  @override
  String toString() => value;
}
