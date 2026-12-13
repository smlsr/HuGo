//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Ownership scope of a vault credential (`user`, `bot`, or `account`). Account-scoped mutations require `credential:admin`.
enum CredentialScope {
  @JsonValue(r'user')
  user(r'user'),
  @JsonValue(r'bot')
  bot(r'bot'),
  @JsonValue(r'account')
  account(r'account');

  const CredentialScope(this.value);

  final String value;

  @override
  String toString() => value;
}
