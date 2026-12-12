// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_link_poll_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceLinkPollResponseCWProxy {
  DeviceLinkPollResponse status(DeviceLinkPollResponseStatusEnum status);

  DeviceLinkPollResponse intervalSeconds(int? intervalSeconds);

  DeviceLinkPollResponse deviceId(String? deviceId);

  DeviceLinkPollResponse accountId(String? accountId);

  DeviceLinkPollResponse accountSlug(String? accountSlug);

  DeviceLinkPollResponse credential(String? credential);

  DeviceLinkPollResponse tokenType(String? tokenType);

  DeviceLinkPollResponse expiresAt(DateTime? expiresAt);

  DeviceLinkPollResponse device(Device? device);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkPollResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkPollResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkPollResponse call({
    DeviceLinkPollResponseStatusEnum status,
    int? intervalSeconds,
    String? deviceId,
    String? accountId,
    String? accountSlug,
    String? credential,
    String? tokenType,
    DateTime? expiresAt,
    Device? device,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceLinkPollResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceLinkPollResponse.copyWith.fieldName(...)`
class _$DeviceLinkPollResponseCWProxyImpl
    implements _$DeviceLinkPollResponseCWProxy {
  const _$DeviceLinkPollResponseCWProxyImpl(this._value);

  final DeviceLinkPollResponse _value;

  @override
  DeviceLinkPollResponse status(DeviceLinkPollResponseStatusEnum status) =>
      this(status: status);

  @override
  DeviceLinkPollResponse intervalSeconds(int? intervalSeconds) =>
      this(intervalSeconds: intervalSeconds);

  @override
  DeviceLinkPollResponse deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  DeviceLinkPollResponse accountId(String? accountId) =>
      this(accountId: accountId);

  @override
  DeviceLinkPollResponse accountSlug(String? accountSlug) =>
      this(accountSlug: accountSlug);

  @override
  DeviceLinkPollResponse credential(String? credential) =>
      this(credential: credential);

  @override
  DeviceLinkPollResponse tokenType(String? tokenType) =>
      this(tokenType: tokenType);

  @override
  DeviceLinkPollResponse expiresAt(DateTime? expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  DeviceLinkPollResponse device(Device? device) => this(device: device);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkPollResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkPollResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkPollResponse call({
    Object? status = const $CopyWithPlaceholder(),
    Object? intervalSeconds = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? accountSlug = const $CopyWithPlaceholder(),
    Object? credential = const $CopyWithPlaceholder(),
    Object? tokenType = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? device = const $CopyWithPlaceholder(),
  }) {
    return DeviceLinkPollResponse(
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as DeviceLinkPollResponseStatusEnum,
      intervalSeconds: intervalSeconds == const $CopyWithPlaceholder()
          ? _value.intervalSeconds
          // ignore: cast_nullable_to_non_nullable
          : intervalSeconds as int?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      accountSlug: accountSlug == const $CopyWithPlaceholder()
          ? _value.accountSlug
          // ignore: cast_nullable_to_non_nullable
          : accountSlug as String?,
      credential: credential == const $CopyWithPlaceholder()
          ? _value.credential
          // ignore: cast_nullable_to_non_nullable
          : credential as String?,
      tokenType: tokenType == const $CopyWithPlaceholder()
          ? _value.tokenType
          // ignore: cast_nullable_to_non_nullable
          : tokenType as String?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
      device: device == const $CopyWithPlaceholder()
          ? _value.device
          // ignore: cast_nullable_to_non_nullable
          : device as Device?,
    );
  }
}

extension $DeviceLinkPollResponseCopyWith on DeviceLinkPollResponse {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceLinkPollResponse.copyWith(...)` or like so:`instanceOfDeviceLinkPollResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceLinkPollResponseCWProxy get copyWith =>
      _$DeviceLinkPollResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceLinkPollResponse _$DeviceLinkPollResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DeviceLinkPollResponse',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['status']);
    final val = DeviceLinkPollResponse(
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$DeviceLinkPollResponseStatusEnumEnumMap, v),
      ),
      intervalSeconds: $checkedConvert(
        'interval_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      accountSlug: $checkedConvert('account_slug', (v) => v as String?),
      credential: $checkedConvert('credential', (v) => v as String?),
      tokenType: $checkedConvert('token_type', (v) => v as String?),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      device: $checkedConvert(
        'device',
        (v) => v == null ? null : Device.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'intervalSeconds': 'interval_seconds',
    'deviceId': 'device_id',
    'accountId': 'account_id',
    'accountSlug': 'account_slug',
    'tokenType': 'token_type',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$DeviceLinkPollResponseToJson(
  DeviceLinkPollResponse instance,
) => <String, dynamic>{
  'status': _$DeviceLinkPollResponseStatusEnumEnumMap[instance.status]!,
  'interval_seconds': ?instance.intervalSeconds,
  'device_id': ?instance.deviceId,
  'account_id': ?instance.accountId,
  'account_slug': ?instance.accountSlug,
  'credential': ?instance.credential,
  'token_type': ?instance.tokenType,
  'expires_at': ?instance.expiresAt?.toIso8601String(),
  'device': ?instance.device?.toJson(),
};

const _$DeviceLinkPollResponseStatusEnumEnumMap = {
  DeviceLinkPollResponseStatusEnum.pending: 'pending',
  DeviceLinkPollResponseStatusEnum.linked: 'linked',
};
