//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Where a slot renders. `system_stable` sits before the provider cache breakpoint; `system_volatile` is frozen per run; `user_prefix`/`user_suffix` render per turn; `side_system`/`side_user` feed side calls.
enum PromptPlacement {
  @JsonValue(r'system_stable')
  systemStable(r'system_stable'),
  @JsonValue(r'system_volatile')
  systemVolatile(r'system_volatile'),
  @JsonValue(r'user_prefix')
  userPrefix(r'user_prefix'),
  @JsonValue(r'user_suffix')
  userSuffix(r'user_suffix'),
  @JsonValue(r'side_system')
  sideSystem(r'side_system'),
  @JsonValue(r'side_user')
  sideUser(r'side_user');

  const PromptPlacement(this.value);

  final String value;

  @override
  String toString() => value;
}
