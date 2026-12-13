//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Who produced the value.
enum KVProvenance {
  @JsonValue(r'person')
  person(r'person'),
  @JsonValue(r'bot')
  bot(r'bot'),
  @JsonValue(r'import')
  import_(r'import'),
  @JsonValue(r'routine')
  routine(r'routine'),
  @JsonValue(r'a2a')
  a2a(r'a2a');

  const KVProvenance(this.value);

  final String value;

  @override
  String toString() => value;
}
