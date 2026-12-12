// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'update_credential_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpdateCredentialRequestCWProxy {
  UpdateCredentialRequest expectedVersion(int expectedVersion);

  UpdateCredentialRequest name(String? name);

  UpdateCredentialRequest sitePatterns(List<String>? sitePatterns);

  UpdateCredentialRequest usernameHint(String? usernameHint);

  UpdateCredentialRequest allowedTools(List<String>? allowedTools);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateCredentialRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateCredentialRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateCredentialRequest call({
    int expectedVersion,
    String? name,
    List<String>? sitePatterns,
    String? usernameHint,
    List<String>? allowedTools,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpdateCredentialRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpdateCredentialRequest.copyWith.fieldName(...)`
class _$UpdateCredentialRequestCWProxyImpl
    implements _$UpdateCredentialRequestCWProxy {
  const _$UpdateCredentialRequestCWProxyImpl(this._value);

  final UpdateCredentialRequest _value;

  @override
  UpdateCredentialRequest expectedVersion(int expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  UpdateCredentialRequest name(String? name) => this(name: name);

  @override
  UpdateCredentialRequest sitePatterns(List<String>? sitePatterns) =>
      this(sitePatterns: sitePatterns);

  @override
  UpdateCredentialRequest usernameHint(String? usernameHint) =>
      this(usernameHint: usernameHint);

  @override
  UpdateCredentialRequest allowedTools(List<String>? allowedTools) =>
      this(allowedTools: allowedTools);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateCredentialRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateCredentialRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateCredentialRequest call({
    Object? expectedVersion = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? sitePatterns = const $CopyWithPlaceholder(),
    Object? usernameHint = const $CopyWithPlaceholder(),
    Object? allowedTools = const $CopyWithPlaceholder(),
  }) {
    return UpdateCredentialRequest(
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      sitePatterns: sitePatterns == const $CopyWithPlaceholder()
          ? _value.sitePatterns
          // ignore: cast_nullable_to_non_nullable
          : sitePatterns as List<String>?,
      usernameHint: usernameHint == const $CopyWithPlaceholder()
          ? _value.usernameHint
          // ignore: cast_nullable_to_non_nullable
          : usernameHint as String?,
      allowedTools: allowedTools == const $CopyWithPlaceholder()
          ? _value.allowedTools
          // ignore: cast_nullable_to_non_nullable
          : allowedTools as List<String>?,
    );
  }
}

extension $UpdateCredentialRequestCopyWith on UpdateCredentialRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpdateCredentialRequest.copyWith(...)` or like so:`instanceOfUpdateCredentialRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpdateCredentialRequestCWProxy get copyWith =>
      _$UpdateCredentialRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpdateCredentialRequest _$UpdateCredentialRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpdateCredentialRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['expected_version']);
    final val = UpdateCredentialRequest(
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num).toInt(),
      ),
      name: $checkedConvert('name', (v) => v as String?),
      sitePatterns: $checkedConvert(
        'site_patterns',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      usernameHint: $checkedConvert('username_hint', (v) => v as String?),
      allowedTools: $checkedConvert(
        'allowed_tools',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'expectedVersion': 'expected_version',
    'sitePatterns': 'site_patterns',
    'usernameHint': 'username_hint',
    'allowedTools': 'allowed_tools',
  },
);

Map<String, dynamic> _$UpdateCredentialRequestToJson(
  UpdateCredentialRequest instance,
) => <String, dynamic>{
  'expected_version': instance.expectedVersion,
  'name': ?instance.name,
  'site_patterns': ?instance.sitePatterns,
  'username_hint': ?instance.usernameHint,
  'allowed_tools': ?instance.allowedTools,
};
