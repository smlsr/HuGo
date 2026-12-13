// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'rotate_platform_secret_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RotatePlatformSecretRequestCWProxy {
  RotatePlatformSecretRequest plane(String? plane);

  RotatePlatformSecretRequest secretValue(String? secretValue);

  RotatePlatformSecretRequest secretRef(String? secretRef);

  RotatePlatformSecretRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RotatePlatformSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RotatePlatformSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RotatePlatformSecretRequest call({
    String? plane,
    String? secretValue,
    String? secretRef,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRotatePlatformSecretRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRotatePlatformSecretRequest.copyWith.fieldName(...)`
class _$RotatePlatformSecretRequestCWProxyImpl
    implements _$RotatePlatformSecretRequestCWProxy {
  const _$RotatePlatformSecretRequestCWProxyImpl(this._value);

  final RotatePlatformSecretRequest _value;

  @override
  RotatePlatformSecretRequest plane(String? plane) => this(plane: plane);

  @override
  RotatePlatformSecretRequest secretValue(String? secretValue) =>
      this(secretValue: secretValue);

  @override
  RotatePlatformSecretRequest secretRef(String? secretRef) =>
      this(secretRef: secretRef);

  @override
  RotatePlatformSecretRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RotatePlatformSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RotatePlatformSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RotatePlatformSecretRequest call({
    Object? plane = const $CopyWithPlaceholder(),
    Object? secretValue = const $CopyWithPlaceholder(),
    Object? secretRef = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return RotatePlatformSecretRequest(
      plane: plane == const $CopyWithPlaceholder()
          ? _value.plane
          // ignore: cast_nullable_to_non_nullable
          : plane as String?,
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

extension $RotatePlatformSecretRequestCopyWith on RotatePlatformSecretRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRotatePlatformSecretRequest.copyWith(...)` or like so:`instanceOfRotatePlatformSecretRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RotatePlatformSecretRequestCWProxy get copyWith =>
      _$RotatePlatformSecretRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RotatePlatformSecretRequest _$RotatePlatformSecretRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RotatePlatformSecretRequest',
  json,
  ($checkedConvert) {
    final val = RotatePlatformSecretRequest(
      plane: $checkedConvert('plane', (v) => v as String?),
      secretValue: $checkedConvert('secret_value', (v) => v as String?),
      secretRef: $checkedConvert('secret_ref', (v) => v as String?),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'secretValue': 'secret_value', 'secretRef': 'secret_ref'},
);

Map<String, dynamic> _$RotatePlatformSecretRequestToJson(
  RotatePlatformSecretRequest instance,
) => <String, dynamic>{
  'plane': ?instance.plane,
  'secret_value': ?instance.secretValue,
  'secret_ref': ?instance.secretRef,
  'reason': ?instance.reason,
};
