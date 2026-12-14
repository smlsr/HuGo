//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Credential plane backing the resolved completion model.
enum JevKeySource {
  @JsonValue(r'cloud_bifrost')
  JevKeySourceCloudBifrost(r'cloud_bifrost'),
  @JsonValue(r'team_byok')
  JevKeySourceTeamByok(r'team_byok'),
  @JsonValue(r'personal_byok')
  JevKeySourcePersonalByok(r'personal_byok');

  const JevKeySource(this.value);

  final String value;

  @override
  String toString() => value;
}
