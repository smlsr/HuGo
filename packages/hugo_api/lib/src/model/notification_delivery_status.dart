//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Per-endpoint delivery outcome for a universal notification (matches `notification_deliveries.status` CHECK constraint 1-to-1).
enum NotificationDeliveryStatus {
  @JsonValue(r'queued')
  NotificationDeliveryStatusQueued(r'queued'),
  @JsonValue(r'sent')
  NotificationDeliveryStatusSent(r'sent'),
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
