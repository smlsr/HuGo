//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Maximum model cost tier allowed when JEV scores candidate models under a routing profile.
enum JevMaxCostTier {
  @JsonValue(r'economy')
  JevMaxCostTierEconomy(r'economy'),
  @JsonValue(r'standard')
  JevMaxCostTierStandard(r'standard'),
  @JsonValue(r'flagship')
  JevMaxCostTierFlagship(r'flagship');

  const JevMaxCostTier(this.value);

  final String value;

  @override
  String toString() => value;
}
