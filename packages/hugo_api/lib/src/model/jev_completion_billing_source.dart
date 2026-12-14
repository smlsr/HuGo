//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Billing source for the target model completion (JEV dip is always billed to HuGo Cloud separately when `selection_mode` is `auto` or `profile`).
enum JevCompletionBillingSource {
  @JsonValue(r'hugo_cloud')
  JevCompletionBillingSourceHugoCloud(r'hugo_cloud'),
  @JsonValue(r'tenant_byok')
  JevCompletionBillingSourceTenantByok(r'tenant_byok'),
  @JsonValue(r'personal_byok')
  JevCompletionBillingSourcePersonalByok(r'personal_byok');

  const JevCompletionBillingSource(this.value);

  final String value;

  @override
  String toString() => value;
}
