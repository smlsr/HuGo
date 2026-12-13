//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Three-tier model source grouping for bot selection.
enum InferenceTierKind {
  @JsonValue(r'hugo_inference')
  hugoInference(r'hugo_inference'),
  @JsonValue(r'team_org')
  teamOrg(r'team_org'),
  @JsonValue(r'personal_byok')
  personalByok(r'personal_byok');

  const InferenceTierKind(this.value);

  final String value;

  @override
  String toString() => value;
}
