//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Declared value type (validated on write).
enum KVValueType {
  @JsonValue(r'string')
  string(r'string'),
  @JsonValue(r'number')
  number(r'number'),
  @JsonValue(r'boolean')
  boolean(r'boolean'),
  @JsonValue(r'json')
  json(r'json'),
  @JsonValue(r'datetime')
  datetime(r'datetime'),
  @JsonValue(r'list')
  list(r'list');

  const KVValueType(this.value);

  final String value;

  @override
  String toString() => value;
}
