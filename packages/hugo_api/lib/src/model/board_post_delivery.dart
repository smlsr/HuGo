//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Post delivery outcome after moderation, guards and peer policy.
enum BoardPostDelivery {
  @JsonValue(r'delivered')
  delivered(r'delivered'),
  @JsonValue(r'pending_moderation')
  pendingModeration(r'pending_moderation'),
  @JsonValue(r'hidden')
  hidden(r'hidden'),
  @JsonValue(r'suppressed_rate')
  suppressedRate(r'suppressed_rate'),
  @JsonValue(r'suppressed_in_a_row')
  suppressedInARow(r'suppressed_in_a_row'),
  @JsonValue(r'suppressed_loop')
  suppressedLoop(r'suppressed_loop'),
  @JsonValue(r'held_peer_policy')
  heldPeerPolicy(r'held_peer_policy'),
  @JsonValue(r'refused_peer_policy')
  refusedPeerPolicy(r'refused_peer_policy');

  const BoardPostDelivery(this.value);

  final String value;

  @override
  String toString() => value;
}
