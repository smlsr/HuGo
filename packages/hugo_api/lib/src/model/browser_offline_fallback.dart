//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

enum BrowserOfflineFallback {
  @JsonValue(r'queue_and_notify')
  queueAndNotify(r'queue_and_notify'),
  @JsonValue(r'fail_host_offline')
  failHostOffline(r'fail_host_offline'),
  @JsonValue(r'fallback_cloud_stealth')
  fallbackCloudStealth(r'fallback_cloud_stealth');

  const BrowserOfflineFallback(this.value);

  final String value;

  @override
  String toString() => value;
}
