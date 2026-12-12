//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Public health status of one probed cloud service.
enum PublicServiceHealthStatus {
  @JsonValue(r'operational')
  operational(r'operational'),
  @JsonValue(r'degraded')
  degraded(r'degraded'),
  @JsonValue(r'down')
  down(r'down');

  const PublicServiceHealthStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
