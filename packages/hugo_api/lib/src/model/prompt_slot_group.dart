//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Slot group (the configurable stage templates of CR-018).
enum PromptSlotGroup {
  @JsonValue(r'soul')
  soul(r'soul'),
  @JsonValue(r'runtime_contract')
  runtimeContract(r'runtime_contract'),
  @JsonValue(r'temporal')
  temporal(r'temporal'),
  @JsonValue(r'skills')
  skills(r'skills'),
  @JsonValue(r'memory')
  memory(r'memory'),
  @JsonValue(r'context')
  context(r'context'),
  @JsonValue(r'router')
  router(r'router'),
  @JsonValue(r'preflight')
  preflight(r'preflight'),
  @JsonValue(r'computer_use')
  computerUse(r'computer_use'),
  @JsonValue(r'approval')
  approval(r'approval'),
  @JsonValue(r'routine')
  routine(r'routine'),
  @JsonValue(r'envelope')
  envelope(r'envelope'),
  @JsonValue(r'compaction')
  compaction(r'compaction'),
  @JsonValue(r'learning')
  learning(r'learning'),
  @JsonValue(r'subagent')
  subagent(r'subagent'),
  @JsonValue(r'repair')
  repair(r'repair'),
  @JsonValue(r'teach')
  teach(r'teach'),
  @JsonValue(r'selector')
  selector(r'selector');

  const PromptSlotGroup(this.value);

  final String value;

  @override
  String toString() => value;
}
