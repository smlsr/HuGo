// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_link_approve_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceLinkApproveResponseCWProxy {
  DeviceLinkApproveResponse status(DeviceLinkApproveResponseStatusEnum status);

  DeviceLinkApproveResponse userCode(String userCode);

  DeviceLinkApproveResponse accountId(String accountId);

  DeviceLinkApproveResponse approvedBy(String approvedBy);

  DeviceLinkApproveResponse expiresAt(DateTime expiresAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkApproveResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkApproveResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkApproveResponse call({
    DeviceLinkApproveResponseStatusEnum status,
    String userCode,
    String accountId,
    String approvedBy,
    DateTime expiresAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceLinkApproveResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceLinkApproveResponse.copyWith.fieldName(...)`
class _$DeviceLinkApproveResponseCWProxyImpl
    implements _$DeviceLinkApproveResponseCWProxy {
  const _$DeviceLinkApproveResponseCWProxyImpl(this._value);

  final DeviceLinkApproveResponse _value;

  @override
  DeviceLinkApproveResponse status(
    DeviceLinkApproveResponseStatusEnum status,
  ) => this(status: status);

  @override
  DeviceLinkApproveResponse userCode(String userCode) =>
      this(userCode: userCode);

  @override
  DeviceLinkApproveResponse accountId(String accountId) =>
      this(accountId: accountId);

  @override
  DeviceLinkApproveResponse approvedBy(String approvedBy) =>
      this(approvedBy: approvedBy);

  @override
  DeviceLinkApproveResponse expiresAt(DateTime expiresAt) =>
      this(expiresAt: expiresAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceLinkApproveResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceLinkApproveResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceLinkApproveResponse call({
    Object? status = const $CopyWithPlaceholder(),
    Object? userCode = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? approvedBy = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
  }) {
    return DeviceLinkApproveResponse(
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as DeviceLinkApproveResponseStatusEnum,
      userCode: userCode == const $CopyWithPlaceholder()
          ? _value.userCode
          // ignore: cast_nullable_to_non_nullable
          : userCode as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      approvedBy: approvedBy == const $CopyWithPlaceholder()
          ? _value.approvedBy
          // ignore: cast_nullable_to_non_nullable
          : approvedBy as String,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime,
    );
  }
}

extension $DeviceLinkApproveResponseCopyWith on DeviceLinkApproveResponse {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceLinkApproveResponse.copyWith(...)` or like so:`instanceOfDeviceLinkApproveResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceLinkApproveResponseCWProxy get copyWith =>
      _$DeviceLinkApproveResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceLinkApproveResponse _$DeviceLinkApproveResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DeviceLinkApproveResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'status',
        'user_code',
        'account_id',
        'approved_by',
        'expires_at',
      ],
    );
    final val = DeviceLinkApproveResponse(
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$DeviceLinkApproveResponseStatusEnumEnumMap, v),
      ),
      userCode: $checkedConvert('user_code', (v) => v as String),
      accountId: $checkedConvert('account_id', (v) => v as String),
      approvedBy: $checkedConvert('approved_by', (v) => v as String),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'userCode': 'user_code',
    'accountId': 'account_id',
    'approvedBy': 'approved_by',
    'expiresAt': 'expires_at',
  },
);

Map<String, dynamic> _$DeviceLinkApproveResponseToJson(
  DeviceLinkApproveResponse instance,
) => <String, dynamic>{
  'status': _$DeviceLinkApproveResponseStatusEnumEnumMap[instance.status]!,
  'user_code': instance.userCode,
  'account_id': instance.accountId,
  'approved_by': instance.approvedBy,
  'expires_at': instance.expiresAt.toIso8601String(),
};

const _$DeviceLinkApproveResponseStatusEnumEnumMap = {
  DeviceLinkApproveResponseStatusEnum.approved: 'approved',
};
