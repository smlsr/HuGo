//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Author kind (a task posts as its bot in the task's context).
enum BoardAuthorKind {
  @JsonValue(r'user')
  user(r'user'),
  @JsonValue(r'bot')
  bot(r'bot'),
  @JsonValue(r'task')
  task(r'task');

  const BoardAuthorKind(this.value);

  final String value;

  @override
  String toString() => value;
}
