//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Extraction confidence level for a structured gatherer note.
enum ResearchNoteConfidence {
  @JsonValue(r'high')
  high(r'high'),
  @JsonValue(r'medium')
  medium(r'medium'),
  @JsonValue(r'low')
  low(r'low');

  const ResearchNoteConfidence(this.value);

  final String value;

  @override
  String toString() => value;
}
