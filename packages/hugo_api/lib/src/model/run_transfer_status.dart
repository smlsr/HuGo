//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Transfer phase.
enum RunTransferStatus {
  @JsonValue(r'requested')
  requested(r'requested'),
  @JsonValue(r'parked')
  parked(r'parked'),
  @JsonValue(r'granted')
  granted(r'granted'),
  @JsonValue(r'resumed')
  resumed(r'resumed'),
  @JsonValue(r'failed')
  failed(r'failed'),
  @JsonValue(r'cancelled')
  cancelled(r'cancelled');

  const RunTransferStatus(this.value);

  final String value;

  @override
  String toString() => value;
}
