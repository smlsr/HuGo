//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// What bots may do.
enum BoardBotAccess {
  @JsonValue(r'none')
  none(r'none'),
  @JsonValue(r'read')
  read(r'read'),
  @JsonValue(r'read_post_with_approval')
  readPostWithApproval(r'read_post_with_approval'),
  @JsonValue(r'read_post')
  readPost(r'read_post');

  const BoardBotAccess(this.value);

  final String value;

  @override
  String toString() => value;
}
