//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// KV namespace (`D-082`).
enum KVNamespace {
  @JsonValue(r'bot')
  bot(r'bot'),
  @JsonValue(r'task')
  task(r'task'),
  @JsonValue(r'account')
  account(r'account');

  const KVNamespace(this.value);

  final String value;

  @override
  String toString() => value;
}
