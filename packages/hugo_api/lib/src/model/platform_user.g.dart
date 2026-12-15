// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserCWProxy {
  PlatformUser id(String id);

  PlatformUser email(String email);

  PlatformUser displayName(String displayName);

  PlatformUser status(String status);

  PlatformUser authType(String authType);

  PlatformUser membershipType(PlatformUserMembershipTypeEnum membershipType);

  PlatformUser primaryAccountId(String? primaryAccountId);

  PlatformUser primaryAccountName(String? primaryAccountName);

  PlatformUser primaryAccountSlug(String? primaryAccountSlug);

  PlatformUser primaryAccountKind(
    PlatformUserPrimaryAccountKindEnum? primaryAccountKind,
  );

  PlatformUser primaryRole(String? primaryRole);

  PlatformUser primaryPlanId(String? primaryPlanId);

  PlatformUser primaryPlanName(String? primaryPlanName);

  PlatformUser accountBlocked(bool? accountBlocked);

  PlatformUser personalPlanBlocked(bool? personalPlanBlocked);

  PlatformUser inviteId(String? inviteId);

  PlatformUser invitedPlanId(String? invitedPlanId);

  PlatformUser invitedPlanName(String? invitedPlanName);

  PlatformUser invitedAt(DateTime? invitedAt);

  PlatformUser memberships(List<UserMembershipSummary> memberships);

  PlatformUser createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUser(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUser(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUser call({
    String id,
    String email,
    String displayName,
    String status,
    String authType,
    PlatformUserMembershipTypeEnum membershipType,
    String? primaryAccountId,
    String? primaryAccountName,
    String? primaryAccountSlug,
    PlatformUserPrimaryAccountKindEnum? primaryAccountKind,
    String? primaryRole,
    String? primaryPlanId,
    String? primaryPlanName,
    bool? accountBlocked,
    bool? personalPlanBlocked,
    String? inviteId,
    String? invitedPlanId,
    String? invitedPlanName,
    DateTime? invitedAt,
    List<UserMembershipSummary> memberships,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUser.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUser.copyWith.fieldName(...)`
class _$PlatformUserCWProxyImpl implements _$PlatformUserCWProxy {
  const _$PlatformUserCWProxyImpl(this._value);

  final PlatformUser _value;

  @override
  PlatformUser id(String id) => this(id: id);

  @override
  PlatformUser email(String email) => this(email: email);

  @override
  PlatformUser displayName(String displayName) =>
      this(displayName: displayName);

  @override
  PlatformUser status(String status) => this(status: status);

  @override
  PlatformUser authType(String authType) => this(authType: authType);

  @override
  PlatformUser membershipType(PlatformUserMembershipTypeEnum membershipType) =>
      this(membershipType: membershipType);

  @override
  PlatformUser primaryAccountId(String? primaryAccountId) =>
      this(primaryAccountId: primaryAccountId);

  @override
  PlatformUser primaryAccountName(String? primaryAccountName) =>
      this(primaryAccountName: primaryAccountName);

  @override
  PlatformUser primaryAccountSlug(String? primaryAccountSlug) =>
      this(primaryAccountSlug: primaryAccountSlug);

  @override
  PlatformUser primaryAccountKind(
    PlatformUserPrimaryAccountKindEnum? primaryAccountKind,
  ) => this(primaryAccountKind: primaryAccountKind);

  @override
  PlatformUser primaryRole(String? primaryRole) =>
      this(primaryRole: primaryRole);

  @override
  PlatformUser primaryPlanId(String? primaryPlanId) =>
      this(primaryPlanId: primaryPlanId);

  @override
  PlatformUser primaryPlanName(String? primaryPlanName) =>
      this(primaryPlanName: primaryPlanName);

  @override
  PlatformUser accountBlocked(bool? accountBlocked) =>
      this(accountBlocked: accountBlocked);

  @override
  PlatformUser personalPlanBlocked(bool? personalPlanBlocked) =>
      this(personalPlanBlocked: personalPlanBlocked);

  @override
  PlatformUser inviteId(String? inviteId) => this(inviteId: inviteId);

  @override
  PlatformUser invitedPlanId(String? invitedPlanId) =>
      this(invitedPlanId: invitedPlanId);

  @override
  PlatformUser invitedPlanName(String? invitedPlanName) =>
      this(invitedPlanName: invitedPlanName);

  @override
  PlatformUser invitedAt(DateTime? invitedAt) => this(invitedAt: invitedAt);

  @override
  PlatformUser memberships(List<UserMembershipSummary> memberships) =>
      this(memberships: memberships);

  @override
  PlatformUser createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUser(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUser(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUser call({
    Object? id = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? authType = const $CopyWithPlaceholder(),
    Object? membershipType = const $CopyWithPlaceholder(),
    Object? primaryAccountId = const $CopyWithPlaceholder(),
    Object? primaryAccountName = const $CopyWithPlaceholder(),
    Object? primaryAccountSlug = const $CopyWithPlaceholder(),
    Object? primaryAccountKind = const $CopyWithPlaceholder(),
    Object? primaryRole = const $CopyWithPlaceholder(),
    Object? primaryPlanId = const $CopyWithPlaceholder(),
    Object? primaryPlanName = const $CopyWithPlaceholder(),
    Object? accountBlocked = const $CopyWithPlaceholder(),
    Object? personalPlanBlocked = const $CopyWithPlaceholder(),
    Object? inviteId = const $CopyWithPlaceholder(),
    Object? invitedPlanId = const $CopyWithPlaceholder(),
    Object? invitedPlanName = const $CopyWithPlaceholder(),
    Object? invitedAt = const $CopyWithPlaceholder(),
    Object? memberships = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return PlatformUser(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String,
      authType: authType == const $CopyWithPlaceholder()
          ? _value.authType
          // ignore: cast_nullable_to_non_nullable
          : authType as String,
      membershipType: membershipType == const $CopyWithPlaceholder()
          ? _value.membershipType
          // ignore: cast_nullable_to_non_nullable
          : membershipType as PlatformUserMembershipTypeEnum,
      primaryAccountId: primaryAccountId == const $CopyWithPlaceholder()
          ? _value.primaryAccountId
          // ignore: cast_nullable_to_non_nullable
          : primaryAccountId as String?,
      primaryAccountName: primaryAccountName == const $CopyWithPlaceholder()
          ? _value.primaryAccountName
          // ignore: cast_nullable_to_non_nullable
          : primaryAccountName as String?,
      primaryAccountSlug: primaryAccountSlug == const $CopyWithPlaceholder()
          ? _value.primaryAccountSlug
          // ignore: cast_nullable_to_non_nullable
          : primaryAccountSlug as String?,
      primaryAccountKind: primaryAccountKind == const $CopyWithPlaceholder()
          ? _value.primaryAccountKind
          // ignore: cast_nullable_to_non_nullable
          : primaryAccountKind as PlatformUserPrimaryAccountKindEnum?,
      primaryRole: primaryRole == const $CopyWithPlaceholder()
          ? _value.primaryRole
          // ignore: cast_nullable_to_non_nullable
          : primaryRole as String?,
      primaryPlanId: primaryPlanId == const $CopyWithPlaceholder()
          ? _value.primaryPlanId
          // ignore: cast_nullable_to_non_nullable
          : primaryPlanId as String?,
      primaryPlanName: primaryPlanName == const $CopyWithPlaceholder()
          ? _value.primaryPlanName
          // ignore: cast_nullable_to_non_nullable
          : primaryPlanName as String?,
      accountBlocked: accountBlocked == const $CopyWithPlaceholder()
          ? _value.accountBlocked
          // ignore: cast_nullable_to_non_nullable
          : accountBlocked as bool?,
      personalPlanBlocked: personalPlanBlocked == const $CopyWithPlaceholder()
          ? _value.personalPlanBlocked
          // ignore: cast_nullable_to_non_nullable
          : personalPlanBlocked as bool?,
      inviteId: inviteId == const $CopyWithPlaceholder()
          ? _value.inviteId
          // ignore: cast_nullable_to_non_nullable
          : inviteId as String?,
      invitedPlanId: invitedPlanId == const $CopyWithPlaceholder()
          ? _value.invitedPlanId
          // ignore: cast_nullable_to_non_nullable
          : invitedPlanId as String?,
      invitedPlanName: invitedPlanName == const $CopyWithPlaceholder()
          ? _value.invitedPlanName
          // ignore: cast_nullable_to_non_nullable
          : invitedPlanName as String?,
      invitedAt: invitedAt == const $CopyWithPlaceholder()
          ? _value.invitedAt
          // ignore: cast_nullable_to_non_nullable
          : invitedAt as DateTime?,
      memberships: memberships == const $CopyWithPlaceholder()
          ? _value.memberships
          // ignore: cast_nullable_to_non_nullable
          : memberships as List<UserMembershipSummary>,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $PlatformUserCopyWith on PlatformUser {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUser.copyWith(...)` or like so:`instanceOfPlatformUser.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserCWProxy get copyWith => _$PlatformUserCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUser _$PlatformUserFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformUser',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'email',
        'display_name',
        'status',
        'auth_type',
        'membership_type',
        'memberships',
        'created_at',
      ],
    );
    final val = PlatformUser(
      id: $checkedConvert('id', (v) => v as String),
      email: $checkedConvert('email', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      status: $checkedConvert('status', (v) => v as String),
      authType: $checkedConvert('auth_type', (v) => v as String),
      membershipType: $checkedConvert(
        'membership_type',
        (v) => $enumDecode(_$PlatformUserMembershipTypeEnumEnumMap, v),
      ),
      primaryAccountId: $checkedConvert(
        'primary_account_id',
        (v) => v as String?,
      ),
      primaryAccountName: $checkedConvert(
        'primary_account_name',
        (v) => v as String?,
      ),
      primaryAccountSlug: $checkedConvert(
        'primary_account_slug',
        (v) => v as String?,
      ),
      primaryAccountKind: $checkedConvert(
        'primary_account_kind',
        (v) =>
            $enumDecodeNullable(_$PlatformUserPrimaryAccountKindEnumEnumMap, v),
      ),
      primaryRole: $checkedConvert('primary_role', (v) => v as String?),
      primaryPlanId: $checkedConvert('primary_plan_id', (v) => v as String?),
      primaryPlanName: $checkedConvert(
        'primary_plan_name',
        (v) => v as String?,
      ),
      accountBlocked: $checkedConvert('account_blocked', (v) => v as bool?),
      personalPlanBlocked: $checkedConvert(
        'personal_plan_blocked',
        (v) => v as bool?,
      ),
      inviteId: $checkedConvert('invite_id', (v) => v as String?),
      invitedPlanId: $checkedConvert('invited_plan_id', (v) => v as String?),
      invitedPlanName: $checkedConvert(
        'invited_plan_name',
        (v) => v as String?,
      ),
      invitedAt: $checkedConvert(
        'invited_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      memberships: $checkedConvert(
        'memberships',
        (v) => (v as List<dynamic>)
            .map(
              (e) => UserMembershipSummary.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'displayName': 'display_name',
    'authType': 'auth_type',
    'membershipType': 'membership_type',
    'primaryAccountId': 'primary_account_id',
    'primaryAccountName': 'primary_account_name',
    'primaryAccountSlug': 'primary_account_slug',
    'primaryAccountKind': 'primary_account_kind',
    'primaryRole': 'primary_role',
    'primaryPlanId': 'primary_plan_id',
    'primaryPlanName': 'primary_plan_name',
    'accountBlocked': 'account_blocked',
    'personalPlanBlocked': 'personal_plan_blocked',
    'inviteId': 'invite_id',
    'invitedPlanId': 'invited_plan_id',
    'invitedPlanName': 'invited_plan_name',
    'invitedAt': 'invited_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$PlatformUserToJson(
  PlatformUser instance,
) => <String, dynamic>{
  'id': instance.id,
  'email': instance.email,
  'display_name': instance.displayName,
  'status': instance.status,
  'auth_type': instance.authType,
  'membership_type':
      _$PlatformUserMembershipTypeEnumEnumMap[instance.membershipType]!,
  'primary_account_id': ?instance.primaryAccountId,
  'primary_account_name': ?instance.primaryAccountName,
  'primary_account_slug': ?instance.primaryAccountSlug,
  'primary_account_kind':
      ?_$PlatformUserPrimaryAccountKindEnumEnumMap[instance.primaryAccountKind],
  'primary_role': ?instance.primaryRole,
  'primary_plan_id': ?instance.primaryPlanId,
  'primary_plan_name': ?instance.primaryPlanName,
  'account_blocked': ?instance.accountBlocked,
  'personal_plan_blocked': ?instance.personalPlanBlocked,
  'invite_id': ?instance.inviteId,
  'invited_plan_id': ?instance.invitedPlanId,
  'invited_plan_name': ?instance.invitedPlanName,
  'invited_at': ?instance.invitedAt?.toIso8601String(),
  'memberships': instance.memberships.map((e) => e.toJson()).toList(),
  'created_at': instance.createdAt.toIso8601String(),
};

const _$PlatformUserMembershipTypeEnumEnumMap = {
  PlatformUserMembershipTypeEnum.individual: 'individual',
  PlatformUserMembershipTypeEnum.member: 'member',
};

const _$PlatformUserPrimaryAccountKindEnumEnumMap = {
  PlatformUserPrimaryAccountKindEnum.personal: 'personal',
  PlatformUserPrimaryAccountKindEnum.org: 'org',
};
