// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_link_approve_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceLinkApproveRequestCWProxy {
  DeviceLinkApproveRequest userCode(String? userCode);

  DeviceLinkApproveRequest name(String? name);

  DeviceLinkApproveRequest kind(String? kind);

  DeviceLinkApproveRequest version(String? version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkApproveRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkApproveRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkApproveRequest call({
    String? userCode,
    String? name,
    String? kind,
    String? version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceLinkApproveRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceLinkApproveRequest.copyWith.fieldName(...)`
class _$DeviceLinkApproveRequestCWProxyImpl
    implements _$DeviceLinkApproveRequestCWProxy {
  const _$DeviceLinkApproveRequestCWProxyImpl(this._value);

  final DeviceLinkApproveRequest _value;

  @override
  DeviceLinkApproveRequest userCode(String? userCode) =>
      this(userCode: userCode);

  @override
  DeviceLinkApproveRequest name(String? name) => this(name: name);

  @override
  DeviceLinkApproveRequest kind(String? kind) => this(kind: kind);

  @override
  DeviceLinkApproveRequest version(String? version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkApproveRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkApproveRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkApproveRequest call({
    Object? userCode = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return DeviceLinkApproveRequest(
      userCode: userCode == const $CopyWithPlaceholder()
          ? _value.userCode
          // ignore: cast_nullable_to_non_nullable
          : userCode as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String?,
    );
  }
}

extension $DeviceLinkApproveRequestCopyWith on DeviceLinkApproveRequest {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceLinkApproveRequest.copyWith(...)` or like so:`instanceOfDeviceLinkApproveRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceLinkApproveRequestCWProxy get copyWith =>
      _$DeviceLinkApproveRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceLinkApproveRequest _$DeviceLinkApproveRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('DeviceLinkApproveRequest', json, ($checkedConvert) {
  final val = DeviceLinkApproveRequest(
    userCode: $checkedConvert('user_code', (v) => v as String?),
    name: $checkedConvert('name', (v) => v as String?),
    kind: $checkedConvert('kind', (v) => v as String?),
    version: $checkedConvert('version', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'userCode': 'user_code'});

Map<String, dynamic> _$DeviceLinkApproveRequestToJson(
  DeviceLinkApproveRequest instance,
) => <String, dynamic>{
  'user_code': ?instance.userCode,
  'name': ?instance.name,
  'kind': ?instance.kind,
  'version': ?instance.version,
};
