//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// CR-009 storage object category used for quota accounting and local cache LRU eviction.
enum StorageCategory {
  @JsonValue(r'artifacts')
  artifacts(r'artifacts'),
  @JsonValue(r'recordings')
  recordings(r'recordings'),
  @JsonValue(r'browser_cache')
  browserCache(r'browser_cache'),
  @JsonValue(r'skill_venvs')
  skillVenvs(r'skill_venvs'),
  @JsonValue(r'offline_db')
  offlineDb(r'offline_db'),
  @JsonValue(r'logs_temp')
  logsTemp(r'logs_temp');

  const StorageCategory(this.value);

  final String value;

  @override
  String toString() => value;
}
