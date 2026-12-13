//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

enum BrowserCredentialSource {
  @JsonValue(r'none')
  none(r'none'),
  @JsonValue(r'platform_secret')
  platformSecret(r'platform_secret'),
  @JsonValue(r'byok')
  byok(r'byok'),
  @JsonValue(r'vault_ref')
  vaultRef(r'vault_ref');

  const BrowserCredentialSource(this.value);

  final String value;

  @override
  String toString() => value;
}
