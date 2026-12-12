//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Native or CLI client surface initiating a web-login app auth handoff (CR-017, F30).
enum AppAuthClientKind {
  @JsonValue(r'desktop')
  AppAuthClientKindDesktop(r'desktop'),
  @JsonValue(r'mobile_ios')
  AppAuthClientKindMobileIos(r'mobile_ios'),
  @JsonValue(r'mobile_android')
  AppAuthClientKindMobileAndroid(r'mobile_android'),
  @JsonValue(r'cli')
  AppAuthClientKindCli(r'cli'),
  @JsonValue(r'extension')
  AppAuthClientKindExtension(r'extension');

  const AppAuthClientKind(this.value);

  final String value;

  @override
  String toString() => value;
}
