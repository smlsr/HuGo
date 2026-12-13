//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Board member kind.
enum BoardMemberKind {
  @JsonValue(r'user')
  user(r'user'),
  @JsonValue(r'bot')
  bot(r'bot');

  const BoardMemberKind(this.value);

  final String value;

  @override
  String toString() => value;
}
