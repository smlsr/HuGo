//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Topic state. discussion/data/announcement: open, archived; question: open, answered, closed; task: waiting, ready, working, needs_person, done, failed, cancelled.
enum BoardTopicState {
  @JsonValue(r'open')
  open(r'open'),
  @JsonValue(r'answered')
  answered(r'answered'),
  @JsonValue(r'closed')
  closed(r'closed'),
  @JsonValue(r'archived')
  archived(r'archived'),
  @JsonValue(r'waiting')
  waiting(r'waiting'),
  @JsonValue(r'ready')
  ready(r'ready'),
  @JsonValue(r'working')
  working(r'working'),
  @JsonValue(r'needs_person')
  needsPerson(r'needs_person'),
  @JsonValue(r'done')
  done(r'done'),
  @JsonValue(r'failed')
  failed(r'failed'),
  @JsonValue(r'cancelled')
  cancelled(r'cancelled');

  const BoardTopicState(this.value);

  final String value;

  @override
  String toString() => value;
}
