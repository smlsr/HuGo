//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Model role a slot renders for.
enum PromptModelRole {
  @JsonValue(r'main')
  main(r'main'),
  @JsonValue(r'computer')
  computer(r'computer'),
  @JsonValue(r'approval')
  approval(r'approval'),
  @JsonValue(r'upkeep')
  upkeep(r'upkeep'),
  @JsonValue(r'router')
  router(r'router'),
  @JsonValue(r'selector')
  selector(r'selector');

  const PromptModelRole(this.value);

  final String value;

  @override
  String toString() => value;
}
