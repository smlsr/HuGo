//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Strict execution plane — cloud_bifrost is exclusively for HuGo Inference; direct_provider is for Team BYOK and Personal BYOK bypassing Cloud Bifrost.
enum InferenceRoutingPlane {
  @JsonValue(r'cloud_bifrost')
  cloudBifrost(r'cloud_bifrost'),
  @JsonValue(r'direct_provider')
  directProvider(r'direct_provider');

  const InferenceRoutingPlane(this.value);

  final String value;

  @override
  String toString() => value;
}
