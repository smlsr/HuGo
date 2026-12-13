//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Aggregate public health status of the HUGO cloud fleet.
enum PublicCloudOverallStatus {
  @JsonValue(r'operational')
  operational(r'operational'),
  @JsonValue(r'degraded')
  degraded(r'degraded'),
  @JsonValue(r'outage')
  outage(r'outage');

  const PublicCloudOverallStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
