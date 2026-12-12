//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Kind of secret material sealed in the encrypted credential vault.
enum CredentialKind {
  @JsonValue(r'login')
  login(r'login'),
  @JsonValue(r'password')
  password(r'password'),
  @JsonValue(r'api_token')
  apiToken(r'api_token'),
  @JsonValue(r'totp_seed')
  totpSeed(r'totp_seed'),
  @JsonValue(r'header_bundle')
  headerBundle(r'header_bundle');

  const CredentialKind(this.value);

  final String value;

  @override
  String toString() => value;
}
