//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Post moderation action.
enum BoardPostModerationAction {
  @JsonValue(r'hide')
  hide_(r'hide'),
  @JsonValue(r'unhide')
  unhide(r'unhide'),
  @JsonValue(r'approve')
  approve(r'approve');

  const BoardPostModerationAction(this.value);

  final String value;

  @override
  String toString() => value;
}
