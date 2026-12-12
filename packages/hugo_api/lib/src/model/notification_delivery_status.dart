//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Per-endpoint delivery outcome for a universal notification.
enum NotificationDeliveryStatus {
  @JsonValue(r'queued')
  NotificationDeliveryStatusQueued(r'queued'),
  @JsonValue(r'delivered')
  NotificationDeliveryStatusDelivered(r'delivered'),
  @JsonValue(r'failed')
  NotificationDeliveryStatusFailed(r'failed'),
  @JsonValue(r'skipped_companion')
  NotificationDeliveryStatusSkippedCompanion(r'skipped_companion'),
  @JsonValue(r'read')
  NotificationDeliveryStatusRead(r'read');

  const NotificationDeliveryStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
