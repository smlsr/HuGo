//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Ownership and visibility scope for a natural-language model profile (CR-010).
enum ModelProfileScope {
  @JsonValue(r'user')
  user(r'user'),
  @JsonValue(r'bot')
  bot(r'bot'),
  @JsonValue(r'account')
  account(r'account');

  const ModelProfileScope(this.value);

  final String value;

  @override
  String toString() => value;
}
