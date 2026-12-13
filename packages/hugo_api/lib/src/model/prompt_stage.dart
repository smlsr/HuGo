//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Run pipeline stage (`D-077`): 0 admit, 1 route, 2 precheck, 3 hydrate, 4 assemble, 5 act, 6 compact, 7 settle, 8 deliver, 9 learn.
enum PromptStage {
  @JsonValue(r'admit')
  admit(r'admit'),
  @JsonValue(r'route')
  route(r'route'),
  @JsonValue(r'precheck')
  precheck(r'precheck'),
  @JsonValue(r'hydrate')
  hydrate(r'hydrate'),
  @JsonValue(r'assemble')
  assemble(r'assemble'),
  @JsonValue(r'act')
  act(r'act'),
  @JsonValue(r'compact')
  compact(r'compact'),
  @JsonValue(r'settle')
  settle(r'settle'),
  @JsonValue(r'deliver')
  deliver(r'deliver'),
  @JsonValue(r'learn')
  learn(r'learn');

  const PromptStage(this.value);

  final String value;

  @override
  String toString() => value;
}
