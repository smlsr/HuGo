//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Stage or side-call outcome.
enum PipelineOutcome {
  @JsonValue(r'ok')
  ok(r'ok'),
  @JsonValue(r'skipped')
  skipped(r'skipped'),
  @JsonValue(r'fallback')
  fallback(r'fallback'),
  @JsonValue(r'repaired')
  repaired(r'repaired'),
  @JsonValue(r'failed')
  failed(r'failed'),
  @JsonValue(r'circuit_open')
  circuitOpen(r'circuit_open'),
  @JsonValue(r'budget_exhausted')
  budgetExhausted(r'budget_exhausted');

  const PipelineOutcome(this.value);

  final String value;

  @override
  String toString() => value;
}
