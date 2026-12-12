//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// HuGo client or runtime platform governed by `client_version_policies` (`D-051`).
enum ClientPlatform {
  @JsonValue(r'macos')
  macos(r'macos'),
  @JsonValue(r'windows')
  windows(r'windows'),
  @JsonValue(r'linux')
  linux(r'linux'),
  @JsonValue(r'ios')
  ios(r'ios'),
  @JsonValue(r'android')
  android(r'android'),
  @JsonValue(r'web')
  web(r'web'),
  @JsonValue(r'hugod')
  hugod(r'hugod');

  const ClientPlatform(this.value);

  final String value;

  @override
  String toString() => value;
}
