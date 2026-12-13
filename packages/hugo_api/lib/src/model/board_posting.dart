//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Who may post.
enum BoardPosting {
  @JsonValue(r'members')
  members(r'members'),
  @JsonValue(r'bots_and_members')
  botsAndMembers(r'bots_and_members'),
  @JsonValue(r'moderators')
  moderators(r'moderators');

  const BoardPosting(this.value);

  final String value;

  @override
  String toString() => value;
}
