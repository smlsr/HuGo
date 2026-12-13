//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// `checkpoint` parks and resumes from the snapshot; `live` drains the current step and hands over without parking a waiting person.
enum RunTransferMode {
  @JsonValue(r'checkpoint')
  checkpoint(r'checkpoint'),
  @JsonValue(r'live')
  live(r'live');

  const RunTransferMode(this.value);

  final String value;

  @override
  String toString() => value;
}
