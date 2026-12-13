//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Delivery outcome of an inbound peer message.
enum PeerDelivery {
  @JsonValue(r'delivered')
  delivered(r'delivered'),
  @JsonValue(r'pending_approval')
  pendingApproval(r'pending_approval'),
  @JsonValue(r'held')
  held(r'held'),
  @JsonValue(r'refused')
  refused(r'refused');

  const PeerDelivery(this.value);

  final String value;

  @override
  String toString() => value;
}
