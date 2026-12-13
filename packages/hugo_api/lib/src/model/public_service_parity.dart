//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Version parity of a probed service relative to the responding API gateway build.
enum PublicServiceParity {
  @JsonValue(r'synced')
  synced(r'synced'),
  @JsonValue(r'drift')
  drift(r'drift');

  const PublicServiceParity(this.value);

  final String value;

  @override
  String toString() => value;
}
