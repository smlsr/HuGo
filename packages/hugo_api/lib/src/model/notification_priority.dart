//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Universal notification urgency tier.
enum NotificationPriority {
  @JsonValue(r'low')
  NotificationPriorityLow(r'low'),
  @JsonValue(r'normal')
  NotificationPriorityNormal(r'normal'),
  @JsonValue(r'high')
  NotificationPriorityHigh(r'high'),
  @JsonValue(r'urgent')
  NotificationPriorityUrgent(r'urgent');

  const NotificationPriority(this.value);

  final String value;

  @override
  String toString() => value;
}
