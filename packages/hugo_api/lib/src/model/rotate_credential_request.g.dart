// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'rotate_credential_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RotateCredentialRequestCWProxy {
  RotateCredentialRequest expectedVersion(int expectedVersion);

  RotateCredentialRequest payload(Map<String, String>? payload);

  RotateCredentialRequest sitePatterns(List<String>? sitePatterns);

  RotateCredentialRequest usernameHint(String? usernameHint);

  RotateCredentialRequest allowedTools(List<String>? allowedTools);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RotateCredentialRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RotateCredentialRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RotateCredentialRequest call({
    int expectedVersion,
    Map<String, String>? payload,
    List<String>? sitePatterns,
    String? usernameHint,
    List<String>? allowedTools,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRotateCredentialRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRotateCredentialRequest.copyWith.fieldName(...)`
class _$RotateCredentialRequestCWProxyImpl
    implements _$RotateCredentialRequestCWProxy {
  const _$RotateCredentialRequestCWProxyImpl(this._value);

  final RotateCredentialRequest _value;

  @override
  RotateCredentialRequest expectedVersion(int expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  RotateCredentialRequest payload(Map<String, String>? payload) =>
      this(payload: payload);

  @override
  RotateCredentialRequest sitePatterns(List<String>? sitePatterns) =>
      this(sitePatterns: sitePatterns);

  @override
  RotateCredentialRequest usernameHint(String? usernameHint) =>
      this(usernameHint: usernameHint);

  @override
  RotateCredentialRequest allowedTools(List<String>? allowedTools) =>
      this(allowedTools: allowedTools);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RotateCredentialRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RotateCredentialRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RotateCredentialRequest call({
    Object? expectedVersion = const $CopyWithPlaceholder(),
    Object? payload = const $CopyWithPlaceholder(),
    Object? sitePatterns = const $CopyWithPlaceholder(),
    Object? usernameHint = const $CopyWithPlaceholder(),
    Object? allowedTools = const $CopyWithPlaceholder(),
  }) {
    return RotateCredentialRequest(
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int,
      payload: payload == const $CopyWithPlaceholder()
          ? _value.payload
          // ignore: cast_nullable_to_non_nullable
          : payload as Map<String, String>?,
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

extension $RotateCredentialRequestCopyWith on RotateCredentialRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRotateCredentialRequest.copyWith(...)` or like so:`instanceOfRotateCredentialRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RotateCredentialRequestCWProxy get copyWith =>
      _$RotateCredentialRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RotateCredentialRequest _$RotateCredentialRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RotateCredentialRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['expected_version']);
    final val = RotateCredentialRequest(
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num).toInt(),
      ),
      payload: $checkedConvert(
        'payload',
        (v) => (v as Map<String, dynamic>?)?.map(
          (k, e) => MapEntry(k, e as String),
        ),
      ),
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

Map<String, dynamic> _$RotateCredentialRequestToJson(
  RotateCredentialRequest instance,
) => <String, dynamic>{
  'expected_version': instance.expectedVersion,
  'payload': ?instance.payload,
  'site_patterns': ?instance.sitePatterns,
  'username_hint': ?instance.usernameHint,
  'allowed_tools': ?instance.allowedTools,
};
