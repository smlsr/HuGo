//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// What the sender expects: `resume` wakes the sender with the reply, `poll` waits to be read.
enum DirectMessageReply {
  @JsonValue(r'resume')
  resume(r'resume'),
  @JsonValue(r'poll')
  poll(r'poll'),
  @JsonValue(r'none')
  none(r'none');

  const DirectMessageReply(this.value);

  final String value;

  @override
  String toString() => value;
}
