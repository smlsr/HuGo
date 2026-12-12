//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Explicit knowledge partition layer (`agent_knowledge`, `task_knowledge`, or `global_knowledge`).
enum KnowledgeLayer {
  @JsonValue(r'agent_knowledge')
  agentKnowledge(r'agent_knowledge'),
  @JsonValue(r'task_knowledge')
  taskKnowledge(r'task_knowledge'),
  @JsonValue(r'global_knowledge')
  globalKnowledge(r'global_knowledge');

  const KnowledgeLayer(this.value);

  final String value;

  @override
  String toString() => value;
}
