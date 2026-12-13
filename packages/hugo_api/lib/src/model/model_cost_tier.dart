//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Normalized relative model cost tier (CR-010).
enum ModelCostTier {
  @JsonValue(r'economy')
  economy(r'economy'),
  @JsonValue(r'standard')
  standard(r'standard'),
  @JsonValue(r'flagship')
  flagship(r'flagship'),
  @JsonValue(r'unlimited')
  unlimited(r'unlimited');

  const ModelCostTier(this.value);

  final String value;

  @override
  String toString() => value;
}
