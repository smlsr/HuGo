//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Plugin registry listing visibility and review tier (`first_party`, `featured`, `community`, or tenant-private `private`).
enum RegistryListing {
  @JsonValue(r'first_party')
  firstParty(r'first_party'),
  @JsonValue(r'featured')
  featured(r'featured'),
  @JsonValue(r'community')
  community(r'community'),
  @JsonValue(r'private')
  private(r'private');

  const RegistryListing(this.value);

  final String value;

  @override
  String toString() => value;
}
