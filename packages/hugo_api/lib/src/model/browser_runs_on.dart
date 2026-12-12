//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

enum BrowserRunsOn {
  @JsonValue(r'host')
  host(r'host'),
  @JsonValue(r'computer')
  computer(r'computer'),
  @JsonValue(r'cloud')
  cloud(r'cloud'),
  @JsonValue(r'gateway')
  gateway(r'gateway');

  const BrowserRunsOn(this.value);

  final String value;

  @override
  String toString() => value;
}
