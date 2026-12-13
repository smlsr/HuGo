//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// How a layer combines with the layers above it. Locked slots accept only `append` below platform.
enum PromptMergeMode {
  @JsonValue(r'replace')
  replace(r'replace'),
  @JsonValue(r'append')
  append(r'append'),
  @JsonValue(r'prepend')
  prepend(r'prepend'),
  @JsonValue(r'disable')
  disable(r'disable');

  const PromptMergeMode(this.value);

  final String value;

  @override
  String toString() => value;
}
