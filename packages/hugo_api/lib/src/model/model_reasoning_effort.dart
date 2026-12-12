//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Adaptive or explicit reasoning effort depth ceiling (CR-010).
enum ModelReasoningEffort {
  @JsonValue(r'auto')
  auto(r'auto'),
  @JsonValue(r'none')
  none(r'none'),
  @JsonValue(r'low')
  low(r'low'),
  @JsonValue(r'medium')
  medium(r'medium'),
  @JsonValue(r'high')
  high(r'high'),
  @JsonValue(r'max')
  max(r'max');

  const ModelReasoningEffort(this.value);

  final String value;

  @override
  String toString() => value;
}
