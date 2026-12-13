//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Notify level.
enum BoardNotifyLevel {
  @JsonValue(r'all')
  all(r'all'),
  @JsonValue(r'mentions')
  mentions(r'mentions'),
  @JsonValue(r'none')
  none(r'none');

  const BoardNotifyLevel(this.value);

  final String value;

  @override
  String toString() => value;
}
