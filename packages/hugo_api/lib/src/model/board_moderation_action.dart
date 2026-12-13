//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Topic moderation action.
enum BoardModerationAction {
  @JsonValue(r'lock')
  lock(r'lock'),
  @JsonValue(r'unlock')
  unlock(r'unlock'),
  @JsonValue(r'pin')
  pin(r'pin'),
  @JsonValue(r'unpin')
  unpin(r'unpin'),
  @JsonValue(r'hide')
  hide_(r'hide'),
  @JsonValue(r'unhide')
  unhide(r'unhide'),
  @JsonValue(r'archive')
  archive(r'archive'),
  @JsonValue(r'reopen')
  reopen(r'reopen');

  const BoardModerationAction(this.value);

  final String value;

  @override
  String toString() => value;
}
