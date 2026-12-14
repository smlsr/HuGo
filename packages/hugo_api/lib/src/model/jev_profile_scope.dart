//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Ownership scope of a JEV routing profile (Platform Cloud, Team/Org, or Individual User).
enum JevProfileScope {
  @JsonValue(r'platform')
  JevProfileScopePlatform(r'platform'),
  @JsonValue(r'team')
  JevProfileScopeTeam(r'team'),
  @JsonValue(r'individual')
  JevProfileScopeIndividual(r'individual');

  const JevProfileScope(this.value);

  final String value;

  @override
  String toString() => value;
}
