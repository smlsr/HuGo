// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'revoke_platform_secret_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RevokePlatformSecretRequestCWProxy {
  RevokePlatformSecretRequest plane(String? plane);

  RevokePlatformSecretRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RevokePlatformSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RevokePlatformSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RevokePlatformSecretRequest call({String? plane, String? reason});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRevokePlatformSecretRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRevokePlatformSecretRequest.copyWith.fieldName(...)`
class _$RevokePlatformSecretRequestCWProxyImpl
    implements _$RevokePlatformSecretRequestCWProxy {
  const _$RevokePlatformSecretRequestCWProxyImpl(this._value);

  final RevokePlatformSecretRequest _value;

  @override
  RevokePlatformSecretRequest plane(String? plane) => this(plane: plane);

  @override
  RevokePlatformSecretRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RevokePlatformSecretRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RevokePlatformSecretRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RevokePlatformSecretRequest call({
    Object? plane = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return RevokePlatformSecretRequest(
      plane: plane == const $CopyWithPlaceholder()
          ? _value.plane
          // ignore: cast_nullable_to_non_nullable
          : plane as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $RevokePlatformSecretRequestCopyWith on RevokePlatformSecretRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRevokePlatformSecretRequest.copyWith(...)` or like so:`instanceOfRevokePlatformSecretRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RevokePlatformSecretRequestCWProxy get copyWith =>
      _$RevokePlatformSecretRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RevokePlatformSecretRequest _$RevokePlatformSecretRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('RevokePlatformSecretRequest', json, ($checkedConvert) {
  final val = RevokePlatformSecretRequest(
    plane: $checkedConvert('plane', (v) => v as String?),
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$RevokePlatformSecretRequestToJson(
  RevokePlatformSecretRequest instance,
) => <String, dynamic>{'plane': ?instance.plane, 'reason': ?instance.reason};
