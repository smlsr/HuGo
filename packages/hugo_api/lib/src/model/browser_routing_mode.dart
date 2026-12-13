//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

enum BrowserRoutingMode {
  @JsonValue(r'auto')
  auto(r'auto'),
  @JsonValue(r'local_only')
  localOnly(r'local_only'),
  @JsonValue(r'cloud_stateless')
  cloudStateless(r'cloud_stateless'),
  @JsonValue(r'cloud_stealth')
  cloudStealth(r'cloud_stealth');

  const BrowserRoutingMode(this.value);

  final String value;

  @override
  String toString() => value;
}
