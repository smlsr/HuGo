//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Account model governance lock mode (CR-010).
enum ModelLockMode {
  @JsonValue(r'unrestricted')
  unrestricted(r'unrestricted'),
  @JsonValue(r'curated')
  curated(r'curated'),
  @JsonValue(r'profile_locked')
  profileLocked(r'profile_locked'),
  @JsonValue(r'cloud_auto_only')
  cloudAutoOnly(r'cloud_auto_only');

  const ModelLockMode(this.value);

  final String value;

  @override
  String toString() => value;
}
