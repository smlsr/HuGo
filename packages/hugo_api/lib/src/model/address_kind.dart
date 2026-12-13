//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Address target kind.
enum AddressKind {
  @JsonValue(r'bot')
  bot(r'bot'),
  @JsonValue(r'task')
  task(r'task');

  const AddressKind(this.value);

  final String value;

  @override
  String toString() => value;
}
