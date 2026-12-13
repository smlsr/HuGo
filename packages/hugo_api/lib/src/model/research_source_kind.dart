//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Read-only evidence source channel collected by the Research Gatherer.
enum ResearchSourceKind {
  @JsonValue(r'web')
  web(r'web'),
  @JsonValue(r'mcp')
  mcp(r'mcp'),
  @JsonValue(r'mail')
  mail(r'mail'),
  @JsonValue(r'doc')
  doc(r'doc'),
  @JsonValue(r'file')
  file(r'file');

  const ResearchSourceKind(this.value);

  final String value;

  @override
  String toString() => value;
}
