//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Why a message was sent.
enum DirectMessageIntent {
  @JsonValue(r'request')
  request(r'request'),
  @JsonValue(r'question')
  question(r'question'),
  @JsonValue(r'result')
  result(r'result'),
  @JsonValue(r'status')
  status(r'status'),
  @JsonValue(r'fyi')
  fyi(r'fyi');

  const DirectMessageIntent(this.value);

  final String value;

  @override
  String toString() => value;
}
