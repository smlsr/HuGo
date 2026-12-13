//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Mechanism used by the web completion page to deliver a single-use exchange code to the client (CR-017, F30).
enum AppAuthCallbackMode {
  @JsonValue(r'loopback_post')
  AppAuthCallbackModeLoopbackPost(r'loopback_post'),
  @JsonValue(r'deep_link')
  AppAuthCallbackModeDeepLink(r'deep_link'),
  @JsonValue(r'manual_code')
  AppAuthCallbackModeManualCode(r'manual_code');

  const AppAuthCallbackMode(this.value);

  final String value;

  @override
  String toString() => value;
}
