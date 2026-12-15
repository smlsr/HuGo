// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserCreateRequestCWProxy {
  PlatformUserCreateRequest email(String email);

  PlatformUserCreateRequest displayName(String displayName);

  PlatformUserCreateRequest membershipType(
    PlatformUserCreateRequestMembershipTypeEnum? membershipType,
  );

  PlatformUserCreateRequest accountId(String? accountId);

  PlatformUserCreateRequest role(PlatformUserCreateRequestRoleEnum? role);

  PlatformUserCreateRequest planId(String? planId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserCreateRequest call({
    String email,
    String displayName,
    PlatformUserCreateRequestMembershipTypeEnum? membershipType,
    String? accountId,
    PlatformUserCreateRequestRoleEnum? role,
    String? planId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserCreateRequest.copyWith.fieldName(...)`
class _$PlatformUserCreateRequestCWProxyImpl
    implements _$PlatformUserCreateRequestCWProxy {
  const _$PlatformUserCreateRequestCWProxyImpl(this._value);

  final PlatformUserCreateRequest _value;

  @override
  PlatformUserCreateRequest email(String email) => this(email: email);

  @override
  PlatformUserCreateRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  PlatformUserCreateRequest membershipType(
    PlatformUserCreateRequestMembershipTypeEnum? membershipType,
  ) => this(membershipType: membershipType);

  @override
  PlatformUserCreateRequest accountId(String? accountId) =>
      this(accountId: accountId);

  @override
  PlatformUserCreateRequest role(PlatformUserCreateRequestRoleEnum? role) =>
      this(role: role);

  @override
  PlatformUserCreateRequest planId(String? planId) => this(planId: planId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserCreateRequest call({
    Object? email = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? membershipType = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserCreateRequest(
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      membershipType: membershipType == const $CopyWithPlaceholder()
          ? _value.membershipType
          // ignore: cast_nullable_to_non_nullable
          : membershipType as PlatformUserCreateRequestMembershipTypeEnum?,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as PlatformUserCreateRequestRoleEnum?,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String?,
    );
  }
}

extension $PlatformUserCreateRequestCopyWith on PlatformUserCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserCreateRequest.copyWith(...)` or like so:`instanceOfPlatformUserCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserCreateRequestCWProxy get copyWith =>
      _$PlatformUserCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserCreateRequest _$PlatformUserCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformUserCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['email', 'display_name']);
    final val = PlatformUserCreateRequest(
      email: $checkedConvert('email', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      membershipType: $checkedConvert(
        'membership_type',
        (v) => $enumDecodeNullable(
          _$PlatformUserCreateRequestMembershipTypeEnumEnumMap,
          v,
        ),
      ),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      role: $checkedConvert(
        'role',
        (v) =>
            $enumDecodeNullable(_$PlatformUserCreateRequestRoleEnumEnumMap, v),
      ),
      planId: $checkedConvert('plan_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'displayName': 'display_name',
    'membershipType': 'membership_type',
    'accountId': 'account_id',
    'planId': 'plan_id',
  },
);

Map<String, dynamic> _$PlatformUserCreateRequestToJson(
  PlatformUserCreateRequest instance,
) => <String, dynamic>{
  'email': instance.email,
  'display_name': instance.displayName,
  'membership_type':
      ?_$PlatformUserCreateRequestMembershipTypeEnumEnumMap[instance
          .membershipType],
  'account_id': ?instance.accountId,
  'role': ?_$PlatformUserCreateRequestRoleEnumEnumMap[instance.role],
  'plan_id': ?instance.planId,
};

const _$PlatformUserCreateRequestMembershipTypeEnumEnumMap = {
  PlatformUserCreateRequestMembershipTypeEnum.individual: 'individual',
  PlatformUserCreateRequestMembershipTypeEnum.member: 'member',
};

const _$PlatformUserCreateRequestRoleEnumEnumMap = {
  PlatformUserCreateRequestRoleEnum.owner: 'owner',
  PlatformUserCreateRequestRoleEnum.admin: 'admin',
  PlatformUserCreateRequestRoleEnum.member: 'member',
  PlatformUserCreateRequestRoleEnum.viewer: 'viewer',
  PlatformUserCreateRequestRoleEnum.approver: 'approver',
};
