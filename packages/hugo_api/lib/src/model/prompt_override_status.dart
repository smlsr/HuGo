//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Override lifecycle.
enum PromptOverrideStatus {
  @JsonValue(r'draft')
  draft(r'draft'),
  @JsonValue(r'active')
  active(r'active'),
  @JsonValue(r'archived')
  archived(r'archived');

  const PromptOverrideStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
