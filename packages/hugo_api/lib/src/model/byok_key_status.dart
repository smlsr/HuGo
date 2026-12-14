//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Lifecycle status of a vaulted BYOK provider key.
enum ByokKeyStatus {
  @JsonValue(r'active')
  active(r'active'),
  @JsonValue(r'revoked')
  revoked(r'revoked');

  const ByokKeyStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
