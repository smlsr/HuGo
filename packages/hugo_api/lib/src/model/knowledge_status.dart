//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Lifecycle and proposal approval status of a knowledge entry.
enum KnowledgeStatus {
  @JsonValue(r'active')
  active(r'active'),
  @JsonValue(r'proposed')
  proposed(r'proposed'),
  @JsonValue(r'rejected')
  rejected(r'rejected'),
  @JsonValue(r'archived')
  archived(r'archived');

  const KnowledgeStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
