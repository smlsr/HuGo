//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Lifecycle status of a Special Research Mode gatherer bundle (`CR-009`, `D-054`).
enum ResearchStatus {
  @JsonValue(r'decomposing')
  decomposing(r'decomposing'),
  @JsonValue(r'gathering')
  gathering(r'gathering'),
  @JsonValue(r'synthesizing')
  synthesizing(r'synthesizing'),
  @JsonValue(r'done')
  done(r'done'),
  @JsonValue(r'failed')
  failed(r'failed');

  const ResearchStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
