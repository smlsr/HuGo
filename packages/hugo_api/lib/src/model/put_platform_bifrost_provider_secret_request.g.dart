// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_platform_bifrost_provider_secret_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutPlatformBifrostProviderSecretRequestCWProxy {
  PutPlatformBifrostProviderSecretRequest plane(String? plane);

  PutPlatformBifrostProviderSecretRequest credentialSource(
    String? credentialSource,
  );

  PutPlatformBifrostProviderSecretRequest googleBackendMode(
    String? googleBackendMode,
  );

  PutPlatformBifrostProviderSecretRequest secretValue(String? secretValue);

  PutPlatformBifrostProviderSecretRequest secretRef(String? secretRef);

  PutPlatformBifrostProviderSecretRequest vertexProjectId(
    String? vertexProjectId,
  );

  PutPlatformBifrostProviderSecretRequest vertexRegion(String? vertexRegion);

  PutPlatformBifrostProviderSecretRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformBifrostProviderSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformBifrostProviderSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformBifrostProviderSecretRequest call({
    String? plane,
    String? credentialSource,
    String? googleBackendMode,
    String? secretValue,
    String? secretRef,
    String? vertexProjectId,
    String? vertexRegion,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutPlatformBifrostProviderSecretRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutPlatformBifrostProviderSecretRequest.copyWith.fieldName(...)`
class _$PutPlatformBifrostProviderSecretRequestCWProxyImpl
    implements _$PutPlatformBifrostProviderSecretRequestCWProxy {
  const _$PutPlatformBifrostProviderSecretRequestCWProxyImpl(this._value);

  final PutPlatformBifrostProviderSecretRequest _value;

  @override
  PutPlatformBifrostProviderSecretRequest plane(String? plane) =>
      this(plane: plane);

  @override
  PutPlatformBifrostProviderSecretRequest credentialSource(
    String? credentialSource,
  ) => this(credentialSource: credentialSource);

  @override
  PutPlatformBifrostProviderSecretRequest googleBackendMode(
    String? googleBackendMode,
  ) => this(googleBackendMode: googleBackendMode);

  @override
  PutPlatformBifrostProviderSecretRequest secretValue(String? secretValue) =>
      this(secretValue: secretValue);

  @override
  PutPlatformBifrostProviderSecretRequest secretRef(String? secretRef) =>
      this(secretRef: secretRef);

  @override
  PutPlatformBifrostProviderSecretRequest vertexProjectId(
    String? vertexProjectId,
  ) => this(vertexProjectId: vertexProjectId);

  @override
  PutPlatformBifrostProviderSecretRequest vertexRegion(String? vertexRegion) =>
      this(vertexRegion: vertexRegion);

  @override
  PutPlatformBifrostProviderSecretRequest reason(String? reason) =>
      this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformBifrostProviderSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformBifrostProviderSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformBifrostProviderSecretRequest call({
    Object? plane = const $CopyWithPlaceholder(),
    Object? credentialSource = const $CopyWithPlaceholder(),
    Object? googleBackendMode = const $CopyWithPlaceholder(),
    Object? secretValue = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
    Object? vertexProjectId = const $CopyWithPlaceholder(),
    Object? vertexRegion = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return PutPlatformBifrostProviderSecretRequest(
      plane: plane == const $CopyWithPlaceholder()
          ? _value.plane
          // ignore: cast_nullable_to_non_nullable
          : plane as String?,
      credentialSource: credentialSource == const $CopyWithPlaceholder()
          ? _value.credentialSource
          // ignore: cast_nullable_to_non_nullable
          : credentialSource as String?,
      googleBackendMode: googleBackendMode == const $CopyWithPlaceholder()
          ? _value.googleBackendMode
          // ignore: cast_nullable_to_non_nullable
          : googleBackendMode as String?,
      secretValue: secretValue == const $CopyWithPlaceholder()
          ? _value.secretValue
          // ignore: cast_nullable_to_non_nullable
          : secretValue as String?,
      secretRef: secretRef == const $CopyWithPlaceholder()
          ? _value.secretRef
          // ignore: cast_nullable_to_non_nullable
          : secretRef as String?,
      vertexProjectId: vertexProjectId == const $CopyWithPlaceholder()
          ? _value.vertexProjectId
          // ignore: cast_nullable_to_non_nullable
          : vertexProjectId as String?,
      vertexRegion: vertexRegion == const $CopyWithPlaceholder()
          ? _value.vertexRegion
          // ignore: cast_nullable_to_non_nullable
          : vertexRegion as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $PutPlatformBifrostProviderSecretRequestCopyWith
    on PutPlatformBifrostProviderSecretRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutPlatformBifrostProviderSecretRequest.copyWith(...)` or like so:`instanceOfPutPlatformBifrostProviderSecretRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutPlatformBifrostProviderSecretRequestCWProxy get copyWith =>
      _$PutPlatformBifrostProviderSecretRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutPlatformBifrostProviderSecretRequest
_$PutPlatformBifrostProviderSecretRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PutPlatformBifrostProviderSecretRequest',
      json,
      ($checkedConvert) {
        final val = PutPlatformBifrostProviderSecretRequest(
          plane: $checkedConvert('plane', (v) => v as String?),
          credentialSource: $checkedConvert(
            'credential_source',
            (v) => v as String?,
          ),
          googleBackendMode: $checkedConvert(
            'google_backend_mode',
            (v) => v as String?,
          ),
          secretValue: $checkedConvert('secret_value', (v) => v as String?),
          secretRef: $checkedConvert('secret_ref', (v) => v as String?),
          vertexProjectId: $checkedConvert(
            'vertex_project_id',
            (v) => v as String?,
          ),
          vertexRegion: $checkedConvert('vertex_region', (v) => v as String?),
          reason: $checkedConvert('reason', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'credentialSource': 'credential_source',
        'googleBackendMode': 'google_backend_mode',
        'secretValue': 'secret_value',
        'secretRef': 'secret_ref',
        'vertexProjectId': 'vertex_project_id',
        'vertexRegion': 'vertex_region',
      },
    );

Map<String, dynamic> _$PutPlatformBifrostProviderSecretRequestToJson(
  PutPlatformBifrostProviderSecretRequest instance,
) => <String, dynamic>{
  'plane': ?instance.plane,
  'credential_source': ?instance.credentialSource,
  'google_backend_mode': ?instance.googleBackendMode,
  'secret_value': ?instance.secretValue,
  'secret_ref': ?instance.secretRef,
  'vertex_project_id': ?instance.vertexProjectId,
  'vertex_region': ?instance.vertexRegion,
  'reason': ?instance.reason,
};
