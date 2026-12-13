//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// How the model selector resolved the target model (CR-010).
enum ModelDecisionSource {
  @JsonValue(r'direct')
  direct(r'direct'),
  @JsonValue(r'router_fast')
  routerFast(r'router_fast'),
  @JsonValue(r'fallback_heuristic')
  fallbackHeuristic(r'fallback_heuristic');

  const ModelDecisionSource(this.value);

  final String value;

  @override
  String toString() => value;
}
