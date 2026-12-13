//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Owner-set inbound peer communication mode (`D-086`); default `approve_requests`.
enum PeerInboundMode {
  @JsonValue(r'allow_all')
  allowAll(r'allow_all'),
  @JsonValue(r'approve_requests')
  approveRequests(r'approve_requests'),
  @JsonValue(r'deny_all')
  denyAll(r'deny_all');

  const PeerInboundMode(this.value);

  final String value;

  @override
  String toString() => value;
}
