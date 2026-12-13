//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Variable trust. Untrusted variables render only through `{{fence}}`.
enum PromptVarTrust {
  @JsonValue(r'trusted')
  trusted(r'trusted'),
  @JsonValue(r'untrusted')
  untrusted(r'untrusted');

  const PromptVarTrust(this.value);

  final String value;

  @override
  String toString() => value;
}
