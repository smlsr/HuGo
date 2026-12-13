//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// CR-009 storage tier (`cloud` default for companion writes, `host`, or `local_cache`).
enum StorageTier {
  @JsonValue(r'cloud')
  cloud(r'cloud'),
  @JsonValue(r'host')
  host(r'host'),
  @JsonValue(r'local_cache')
  localCache(r'local_cache');

  const StorageTier(this.value);

  final String value;

  @override
  String toString() => value;
}
