//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Who may see and join.
enum BoardVisibility {
  @JsonValue(r'account')
  account(r'account'),
  @JsonValue(r'invite')
  invite(r'invite'),
  @JsonValue(r'public')
  public(r'public');

  const BoardVisibility(this.value);

  final String value;

  @override
  String toString() => value;
}
