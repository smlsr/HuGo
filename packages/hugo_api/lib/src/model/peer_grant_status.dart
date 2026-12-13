//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Standing grant status.
enum PeerGrantStatus {
  @JsonValue(r'approved')
  approved(r'approved'),
  @JsonValue(r'blocked')
  blocked(r'blocked'),
  @JsonValue(r'revoked')
  revoked(r'revoked');

  const PeerGrantStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
