//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Billing cadence for a subscription plan (`CR-033`).
enum PlatformPlanBillingInterval {
  @JsonValue(r'month')
  month(r'month'),
  @JsonValue(r'year')
  year(r'year'),
  @JsonValue(r'custom')
  custom(r'custom');

  const PlatformPlanBillingInterval(this.value);

  final String value;

  @override
  String toString() => value;
}
