//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Namespaced model execution plane (`cloud` or `local`) (CR-010).
enum ModelProviderScope {
  @JsonValue(r'cloud')
  cloud(r'cloud'),
  @JsonValue(r'local')
  local(r'local');

  const ModelProviderScope(this.value);

  final String value;

  @override
  String toString() => value;
}
