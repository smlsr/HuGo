//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// When a subscribed bot is woken.
enum BoardBotWake {
  @JsonValue(r'mentions_only')
  mentionsOnly(r'mentions_only'),
  @JsonValue(r'mentions_and_questions')
  mentionsAndQuestions(r'mentions_and_questions'),
  @JsonValue(r'digest')
  digest(r'digest'),
  @JsonValue(r'never')
  never(r'never');

  const BoardBotWake(this.value);

  final String value;

  @override
  String toString() => value;
}
