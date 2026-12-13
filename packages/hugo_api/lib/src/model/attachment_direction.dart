//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// `input` handed to a task; `output` produced by a task.
enum AttachmentDirection {
  @JsonValue(r'input')
  input(r'input'),
  @JsonValue(r'output')
  output(r'output');

  const AttachmentDirection(this.value);

  final String value;

  @override
  String toString() => value;
}
