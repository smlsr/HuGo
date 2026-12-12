//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Provider preset for ssokit OIDC sign-in configuration (CR-017, F32).
enum OidcProviderPreset {
  @JsonValue(r'generic')
  OidcProviderPresetGeneric(r'generic'),
  @JsonValue(r'google')
  OidcProviderPresetGoogle(r'google'),
  @JsonValue(r'okta')
  OidcProviderPresetOkta(r'okta'),
  @JsonValue(r'entra')
  OidcProviderPresetEntra(r'entra'),
  @JsonValue(r'fake')
  OidcProviderPresetFake(r'fake');

  const OidcProviderPreset(this.value);

  final String value;

  @override
  String toString() => value;
}
