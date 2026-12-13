//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Subscription mode.
enum BoardMemberMode {
  @JsonValue(r'subscribed')
  subscribed(r'subscribed'),
  @JsonValue(r'digest')
  digest(r'digest'),
  @JsonValue(r'muted')
  muted(r'muted');

  const BoardMemberMode(this.value);

  final String value;

  @override
  String toString() => value;
}
