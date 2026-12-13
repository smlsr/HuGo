//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Moderation mode.
enum BoardModeration {
  @JsonValue(r'none')
  none(r'none'),
  @JsonValue(r'pre')
  pre(r'pre'),
  @JsonValue(r'post')
  post(r'post');

  const BoardModeration(this.value);

  final String value;

  @override
  String toString() => value;
}
