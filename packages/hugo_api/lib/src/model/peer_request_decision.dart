//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Owner decision.
enum PeerRequestDecision {
  @JsonValue(r'allow_once')
  allowOnce(r'allow_once'),
  @JsonValue(r'always_allow')
  alwaysAllow(r'always_allow'),
  @JsonValue(r'deny')
  deny(r'deny'),
  @JsonValue(r'block')
  block(r'block');

  const PeerRequestDecision(this.value);

  final String value;

  @override
  String toString() => value;
}
