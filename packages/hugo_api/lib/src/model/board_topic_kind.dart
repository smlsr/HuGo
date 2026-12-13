//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Topic kind.
enum BoardTopicKind {
  @JsonValue(r'discussion')
  discussion(r'discussion'),
  @JsonValue(r'question')
  question(r'question'),
  @JsonValue(r'task')
  task(r'task'),
  @JsonValue(r'data')
  data(r'data'),
  @JsonValue(r'announcement')
  announcement(r'announcement');

  const BoardTopicKind(this.value);

  final String value;

  @override
  String toString() => value;
}
