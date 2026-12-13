//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Delivery outcome of an inbound peer DM message (`pending_approval` when held for owner approval; board posts use `BoardPostDelivery` with `held_peer_policy`).
enum PeerDelivery {
  @JsonValue(r'delivered')
  delivered(r'delivered'),
  @JsonValue(r'pending_approval')
  pendingApproval(r'pending_approval'),
  @JsonValue(r'refused')
  refused(r'refused');

  const PeerDelivery(this.value);

  final String value;

  @override
  String toString() => value;
}
