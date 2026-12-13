//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

enum BrowserBackendHealthState {
  @JsonValue(r'unknown')
  unknown(r'unknown'),
  @JsonValue(r'healthy')
  healthy(r'healthy'),
  @JsonValue(r'degraded')
  degraded(r'degraded'),
  @JsonValue(r'unhealthy')
  unhealthy(r'unhealthy'),
  @JsonValue(r'disabled')
  disabled(r'disabled');

  const BrowserBackendHealthState(this.value);

  final String value;

  @override
  String toString() => value;
}
