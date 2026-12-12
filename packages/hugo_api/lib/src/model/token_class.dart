//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Manageable credential class governing access TTL, max lifetime, idle expiry, and re-authorization behavior (CR-017, F31).
enum TokenClass {
  @JsonValue(r'web_session')
  TokenClassWebSession(r'web_session'),
  @JsonValue(r'interactive_app')
  TokenClassInteractiveApp(r'interactive_app'),
  @JsonValue(r'companion_daemon')
  TokenClassCompanionDaemon(r'companion_daemon'),
  @JsonValue(r'subagent_worker')
  TokenClassSubagentWorker(r'subagent_worker'),
  @JsonValue(r'api_key')
  TokenClassApiKey(r'api_key');

  const TokenClass(this.value);

  final String value;

  @override
  String toString() => value;
}
