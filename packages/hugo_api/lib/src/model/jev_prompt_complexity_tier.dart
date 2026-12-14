//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Complexity bucket inferred from prompt length and task cues.
enum JevPromptComplexityTier {
  @JsonValue(r'simple')
  JevPromptComplexityTierSimple(r'simple'),
  @JsonValue(r'medium')
  JevPromptComplexityTierMedium(r'medium'),
  @JsonValue(r'complex')
  JevPromptComplexityTierComplex(r'complex');

  const JevPromptComplexityTier(this.value);

  final String value;

  @override
  String toString() => value;
}
