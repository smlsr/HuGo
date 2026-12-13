// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_platform_secret_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreatePlatformSecretRequestCWProxy {
  CreatePlatformSecretRequest name(String? name);

  CreatePlatformSecretRequest plane(String? plane);

  CreatePlatformSecretRequest provider(String? provider);

  CreatePlatformSecretRequest service(String? service);

  CreatePlatformSecretRequest secretValue(String? secretValue);

  CreatePlatformSecretRequest secretRef(String? secretRef);

  CreatePlatformSecretRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreatePlatformSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreatePlatformSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreatePlatformSecretRequest call({
    String? name,
    String? plane,
    String? provider,
    String? service,
    String? secretValue,
    String? secretRef,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreatePlatformSecretRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreatePlatformSecretRequest.copyWith.fieldName(...)`
class _$CreatePlatformSecretRequestCWProxyImpl
    implements _$CreatePlatformSecretRequestCWProxy {
  const _$CreatePlatformSecretRequestCWProxyImpl(this._value);

  final CreatePlatformSecretRequest _value;

  @override
  CreatePlatformSecretRequest name(String? name) => this(name: name);

  @override
  CreatePlatformSecretRequest plane(String? plane) => this(plane: plane);

  @override
  CreatePlatformSecretRequest provider(String? provider) =>
      this(provider: provider);

  @override
  CreatePlatformSecretRequest service(String? service) =>
      this(service: service);

  @override
  CreatePlatformSecretRequest secretValue(String? secretValue) =>
      this(secretValue: secretValue);

  @override
  CreatePlatformSecretRequest secretRef(String? secretRef) =>
      this(secretRef: secretRef);

  @override
  CreatePlatformSecretRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreatePlatformSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreatePlatformSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreatePlatformSecretRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? plane = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? service = const $CopyWithPlaceholder(),
    Object? secretValue = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return CreatePlatformSecretRequest(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      plane: plane == const $CopyWithPlaceholder()
          ? _value.plane
          // ignore: cast_nullable_to_non_nullable
          : plane as String?,
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as String?,
      service: service == const $CopyWithPlaceholder()
          ? _value.service
          // ignore: cast_nullable_to_non_nullable
          : service as String?,
      secretValue: secretValue == const $CopyWithPlaceholder()
          ? _value.secretValue
          // ignore: cast_nullable_to_non_nullable
          : secretValue as String?,
      secretRef: secretRef == const $CopyWithPlaceholder()
          ? _value.secretRef
          // ignore: cast_nullable_to_non_nullable
          : secretRef as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $CreatePlatformSecretRequestCopyWith on CreatePlatformSecretRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreatePlatformSecretRequest.copyWith(...)` or like so:`instanceOfCreatePlatformSecretRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreatePlatformSecretRequestCWProxy get copyWith =>
      _$CreatePlatformSecretRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreatePlatformSecretRequest _$CreatePlatformSecretRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreatePlatformSecretRequest',
  json,
  ($checkedConvert) {
    final val = CreatePlatformSecretRequest(
      name: $checkedConvert('name', (v) => v as String?),
      plane: $checkedConvert('plane', (v) => v as String?),
      provider: $checkedConvert('provider', (v) => v as String?),
      service: $checkedConvert('service', (v) => v as String?),
      secretValue: $checkedConvert('secret_value', (v) => v as String?),
      secretRef: $checkedConvert('secret_ref', (v) => v as String?),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'secretValue': 'secret_value', 'secretRef': 'secret_ref'},
);

Map<String, dynamic> _$CreatePlatformSecretRequestToJson(
  CreatePlatformSecretRequest instance,
) => <String, dynamic>{
  'name': ?instance.name,
  'plane': ?instance.plane,
  'provider': ?instance.provider,
  'service': ?instance.service,
  'secret_value': ?instance.secretValue,
  'secret_ref': ?instance.secretRef,
  'reason': ?instance.reason,
};
