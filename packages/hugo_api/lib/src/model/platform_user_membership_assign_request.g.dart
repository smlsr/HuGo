// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_membership_assign_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserMembershipAssignRequestCWProxy {
  PlatformUserMembershipAssignRequest membershipType(
    PlatformUserMembershipAssignRequestMembershipTypeEnum membershipType,
  );

  PlatformUserMembershipAssignRequest accountId(String? accountId);

  PlatformUserMembershipAssignRequest role(
    PlatformUserMembershipAssignRequestRoleEnum? role,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserMembershipAssignRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserMembershipAssignRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserMembershipAssignRequest call({
    PlatformUserMembershipAssignRequestMembershipTypeEnum membershipType,
    String? accountId,
    PlatformUserMembershipAssignRequestRoleEnum? role,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserMembershipAssignRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserMembershipAssignRequest.copyWith.fieldName(...)`
class _$PlatformUserMembershipAssignRequestCWProxyImpl
    implements _$PlatformUserMembershipAssignRequestCWProxy {
  const _$PlatformUserMembershipAssignRequestCWProxyImpl(this._value);

  final PlatformUserMembershipAssignRequest _value;

  @override
  PlatformUserMembershipAssignRequest membershipType(
    PlatformUserMembershipAssignRequestMembershipTypeEnum membershipType,
  ) => this(membershipType: membershipType);

  @override
  PlatformUserMembershipAssignRequest accountId(String? accountId) =>
      this(accountId: accountId);

  @override
  PlatformUserMembershipAssignRequest role(
    PlatformUserMembershipAssignRequestRoleEnum? role,
  ) => this(role: role);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserMembershipAssignRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserMembershipAssignRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserMembershipAssignRequest call({
    Object? membershipType = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserMembershipAssignRequest(
      membershipType: membershipType == const $CopyWithPlaceholder()
          ? _value.membershipType
          // ignore: cast_nullable_to_non_nullable
          : membershipType
                as PlatformUserMembershipAssignRequestMembershipTypeEnum,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as PlatformUserMembershipAssignRequestRoleEnum?,
    );
  }
}

extension $PlatformUserMembershipAssignRequestCopyWith
    on PlatformUserMembershipAssignRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserMembershipAssignRequest.copyWith(...)` or like so:`instanceOfPlatformUserMembershipAssignRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserMembershipAssignRequestCWProxy get copyWith =>
      _$PlatformUserMembershipAssignRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserMembershipAssignRequest
_$PlatformUserMembershipAssignRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformUserMembershipAssignRequest',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['membership_type']);
        final val = PlatformUserMembershipAssignRequest(
          membershipType: $checkedConvert(
            'membership_type',
            (v) => $enumDecode(
              _$PlatformUserMembershipAssignRequestMembershipTypeEnumEnumMap,
              v,
            ),
          ),
          accountId: $checkedConvert('account_id', (v) => v as String?),
          role: $checkedConvert(
            'role',
            (v) => $enumDecodeNullable(
              _$PlatformUserMembershipAssignRequestRoleEnumEnumMap,
              v,
            ),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'membershipType': 'membership_type',
        'accountId': 'account_id',
      },
    );

Map<String, dynamic> _$PlatformUserMembershipAssignRequestToJson(
  PlatformUserMembershipAssignRequest instance,
) => <String, dynamic>{
  'membership_type':
      _$PlatformUserMembershipAssignRequestMembershipTypeEnumEnumMap[instance
          .membershipType]!,
  'account_id': ?instance.accountId,
  'role': ?_$PlatformUserMembershipAssignRequestRoleEnumEnumMap[instance.role],
};

const _$PlatformUserMembershipAssignRequestMembershipTypeEnumEnumMap = {
  PlatformUserMembershipAssignRequestMembershipTypeEnum.individual:
      'individual',
  PlatformUserMembershipAssignRequestMembershipTypeEnum.member: 'member',
};

const _$PlatformUserMembershipAssignRequestRoleEnumEnumMap = {
  PlatformUserMembershipAssignRequestRoleEnum.owner: 'owner',
  PlatformUserMembershipAssignRequestRoleEnum.admin: 'admin',
  PlatformUserMembershipAssignRequestRoleEnum.member: 'member',
  PlatformUserMembershipAssignRequestRoleEnum.viewer: 'viewer',
  PlatformUserMembershipAssignRequestRoleEnum.approver: 'approver',
};
