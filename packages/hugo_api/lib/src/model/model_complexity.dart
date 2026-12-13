//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Router-assigned task complexity tier (CR-010).
enum ModelComplexity {
  @JsonValue(r'easy')
  easy(r'easy'),
  @JsonValue(r'medium')
  medium(r'medium'),
  @JsonValue(r'large')
  large(r'large'),
  @JsonValue(r'expert')
  expert(r'expert');

  const ModelComplexity(this.value);

  final String value;

  @override
  String toString() => value;
}
