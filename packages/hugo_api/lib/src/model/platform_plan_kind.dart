//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Account kind governed by a subscription plan (`personal` or `org`, `CR-033`).
enum PlatformPlanKind {
  @JsonValue(r'personal')
  personal(r'personal'),
  @JsonValue(r'org')
  org(r'org');

  const PlatformPlanKind(this.value);

  final String value;

  @override
  String toString() => value;
}
