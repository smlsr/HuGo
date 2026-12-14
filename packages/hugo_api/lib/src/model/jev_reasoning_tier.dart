//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Reasoning intensity tier selected by JEV prompt inspection.
enum JevReasoningTier {
  @JsonValue(r'low')
  JevReasoningTierLow(r'low'),
  @JsonValue(r'medium')
  JevReasoningTierMedium(r'medium'),
  @JsonValue(r'high')
  JevReasoningTierHigh(r'high');

  const JevReasoningTier(this.value);

  final String value;

  @override
  String toString() => value;
}
