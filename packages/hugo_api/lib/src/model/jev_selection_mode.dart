//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Model selection mode passed to JEV runtime decisioning (`direct` bypasses JEV with zero dip charge; `auto` and `profile` invoke JEV and always bill the dip).
enum JevSelectionMode {
  @JsonValue(r'direct')
  JevSelectionModeDirect(r'direct'),
  @JsonValue(r'auto')
  JevSelectionModeAuto(r'auto'),
  @JsonValue(r'profile')
  JevSelectionModeProfile(r'profile');

  const JevSelectionMode(this.value);

  final String value;

  @override
  String toString() => value;
}
