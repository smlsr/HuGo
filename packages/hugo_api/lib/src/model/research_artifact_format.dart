//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Export format for a compiled cited research deliverable.
enum ResearchArtifactFormat {
  @JsonValue(r'md')
  md(r'md'),
  @JsonValue(r'html')
  html(r'html'),
  @JsonValue(r'pdf')
  pdf(r'pdf');

  const ResearchArtifactFormat(this.value);

  final String value;

  @override
  String toString() => value;
}
