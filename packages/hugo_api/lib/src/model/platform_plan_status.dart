//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Lifecycle status of a subscription plan (`active` or `archived`; referenced plans are archived rather than deleted, `CR-033`).
enum PlatformPlanStatus {
  @JsonValue(r'active')
  active(r'active'),
  @JsonValue(r'archived')
  archived(r'archived');

  const PlatformPlanStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
