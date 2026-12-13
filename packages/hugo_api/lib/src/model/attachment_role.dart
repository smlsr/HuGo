//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Attachment purpose.
enum AttachmentRole {
  @JsonValue(r'input')
  input(r'input'),
  @JsonValue(r'artifact')
  artifact(r'artifact'),
  @JsonValue(r'report')
  report(r'report'),
  @JsonValue(r'screenshot')
  screenshot(r'screenshot'),
  @JsonValue(r'tool_result')
  toolResult(r'tool_result'),
  @JsonValue(r'export')
  export_(r'export'),
  @JsonValue(r'transfer_bundle')
  transferBundle(r'transfer_bundle');

  const AttachmentRole(this.value);

  final String value;

  @override
  String toString() => value;
}
