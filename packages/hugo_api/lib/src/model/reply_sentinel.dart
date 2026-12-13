//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Unattended reply contract outcome: `silent` = `[SILENT]` (no delivery), `needs_input` = `NEEDS INPUT:` (Needs-You item), `failure` = `[RUN_FAILURE]`.
enum ReplySentinel {
  @JsonValue(r'none')
  none(r'none'),
  @JsonValue(r'silent')
  silent(r'silent'),
  @JsonValue(r'needs_input')
  needsInput(r'needs_input'),
  @JsonValue(r'failure')
  failure(r'failure');

  const ReplySentinel(this.value);

  final String value;

  @override
  String toString() => value;
}
