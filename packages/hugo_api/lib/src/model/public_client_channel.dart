//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Distribution channel for a client release or changelog entry.
enum PublicClientChannel {
  @JsonValue(r'stable')
  stable(r'stable'),
  @JsonValue(r'testflight')
  testflight(r'testflight'),
  @JsonValue(r'beta')
  beta(r'beta'),
  @JsonValue(r'early_access')
  earlyAccess(r'early_access');

  const PublicClientChannel(this.value);

  final String value;

  @override
  String toString() => value;
}
