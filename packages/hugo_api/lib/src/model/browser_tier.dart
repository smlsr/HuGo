//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

enum BrowserTier {
  @JsonValue(r'tier1_stateless')
  tier1Stateless(r'tier1_stateless'),
  @JsonValue(r'tier2_local_portal')
  tier2LocalPortal(r'tier2_local_portal'),
  @JsonValue(r'tier3_cloud_stealth')
  tier3CloudStealth(r'tier3_cloud_stealth');

  const BrowserTier(this.value);

  final String value;

  @override
  String toString() => value;
}
