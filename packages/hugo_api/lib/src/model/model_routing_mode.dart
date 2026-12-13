//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Dynamic model selection mode (`cloud`, `profile`, or `manual`) (CR-010).
enum ModelRoutingMode {
  @JsonValue(r'cloud')
  cloud(r'cloud'),
  @JsonValue(r'profile')
  profile(r'profile'),
  @JsonValue(r'manual')
  manual(r'manual');

  const ModelRoutingMode(this.value);

  final String value;

  @override
  String toString() => value;
}
