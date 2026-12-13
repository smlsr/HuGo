//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Supported direct-to-provider BYOK upstream provider.
enum ByokProvider {
  @JsonValue(r'openai')
  openai(r'openai'),
  @JsonValue(r'anthropic')
  anthropic(r'anthropic'),
  @JsonValue(r'google')
  google(r'google'),
  @JsonValue(r'xai')
  xai(r'xai'),
  @JsonValue(r'compat')
  compat(r'compat');

  const ByokProvider(this.value);

  final String value;

  @override
  String toString() => value;
}
