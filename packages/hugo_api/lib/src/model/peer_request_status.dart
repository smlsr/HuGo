//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Peer request status.
enum PeerRequestStatus {
  @JsonValue(r'pending')
  pending(r'pending'),
  @JsonValue(r'approved')
  approved(r'approved'),
  @JsonValue(r'denied')
  denied(r'denied'),
  @JsonValue(r'blocked')
  blocked(r'blocked'),
  @JsonValue(r'expired')
  expired(r'expired');

  const PeerRequestStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
