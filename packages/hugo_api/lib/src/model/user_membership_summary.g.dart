// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'user_membership_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UserMembershipSummaryCWProxy {
  UserMembershipSummary accountId(String accountId);

  UserMembershipSummary accountName(String accountName);

  UserMembershipSummary accountSlug(String accountSlug);

  UserMembershipSummary accountKind(
    UserMembershipSummaryAccountKindEnum accountKind,
  );

  UserMembershipSummary membershipType(
    UserMembershipSummaryMembershipTypeEnum membershipType,
  );

  UserMembershipSummary role(String role);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserMembershipSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserMembershipSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  UserMembershipSummary call({
    String accountId,
    String accountName,
    String accountSlug,
    UserMembershipSummaryAccountKindEnum accountKind,
    UserMembershipSummaryMembershipTypeEnum membershipType,
    String role,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUserMembershipSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUserMembershipSummary.copyWith.fieldName(...)`
class _$UserMembershipSummaryCWProxyImpl
    implements _$UserMembershipSummaryCWProxy {
  const _$UserMembershipSummaryCWProxyImpl(this._value);

  final UserMembershipSummary _value;

  @override
  UserMembershipSummary accountId(String accountId) =>
      this(accountId: accountId);

  @override
  UserMembershipSummary accountName(String accountName) =>
      this(accountName: accountName);

  @override
  UserMembershipSummary accountSlug(String accountSlug) =>
      this(accountSlug: accountSlug);

  @override
  UserMembershipSummary accountKind(
    UserMembershipSummaryAccountKindEnum accountKind,
  ) => this(accountKind: accountKind);

  @override
  UserMembershipSummary membershipType(
    UserMembershipSummaryMembershipTypeEnum membershipType,
  ) => this(membershipType: membershipType);

  @override
  UserMembershipSummary role(String role) => this(role: role);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserMembershipSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserMembershipSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  UserMembershipSummary call({
    Object? accountId = const $CopyWithPlaceholder(),
    Object? accountName = const $CopyWithPlaceholder(),
    Object? accountSlug = const $CopyWithPlaceholder(),
    Object? accountKind = const $CopyWithPlaceholder(),
    Object? membershipType = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
  }) {
    return UserMembershipSummary(
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      accountName: accountName == const $CopyWithPlaceholder()
          ? _value.accountName
          // ignore: cast_nullable_to_non_nullable
          : accountName as String,
      accountSlug: accountSlug == const $CopyWithPlaceholder()
          ? _value.accountSlug
          // ignore: cast_nullable_to_non_nullable
          : accountSlug as String,
      accountKind: accountKind == const $CopyWithPlaceholder()
          ? _value.accountKind
          // ignore: cast_nullable_to_non_nullable
          : accountKind as UserMembershipSummaryAccountKindEnum,
      membershipType: membershipType == const $CopyWithPlaceholder()
          ? _value.membershipType
          // ignore: cast_nullable_to_non_nullable
          : membershipType as UserMembershipSummaryMembershipTypeEnum,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as String,
    );
  }
}

extension $UserMembershipSummaryCopyWith on UserMembershipSummary {
  /// Returns a callable class that can be used as follows: `instanceOfUserMembershipSummary.copyWith(...)` or like so:`instanceOfUserMembershipSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UserMembershipSummaryCWProxy get copyWith =>
      _$UserMembershipSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UserMembershipSummary _$UserMembershipSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UserMembershipSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'account_id',
        'account_name',
        'account_slug',
        'account_kind',
        'membership_type',
        'role',
      ],
    );
    final val = UserMembershipSummary(
      accountId: $checkedConvert('account_id', (v) => v as String),
      accountName: $checkedConvert('account_name', (v) => v as String),
      accountSlug: $checkedConvert('account_slug', (v) => v as String),
      accountKind: $checkedConvert(
        'account_kind',
        (v) => $enumDecode(_$UserMembershipSummaryAccountKindEnumEnumMap, v),
      ),
      membershipType: $checkedConvert(
        'membership_type',
        (v) => $enumDecode(_$UserMembershipSummaryMembershipTypeEnumEnumMap, v),
      ),
      role: $checkedConvert('role', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'accountName': 'account_name',
    'accountSlug': 'account_slug',
    'accountKind': 'account_kind',
    'membershipType': 'membership_type',
  },
);

Map<String, dynamic> _$UserMembershipSummaryToJson(
  UserMembershipSummary instance,
) => <String, dynamic>{
  'account_id': instance.accountId,
  'account_name': instance.accountName,
  'account_slug': instance.accountSlug,
  'account_kind':
      _$UserMembershipSummaryAccountKindEnumEnumMap[instance.accountKind]!,
  'membership_type':
      _$UserMembershipSummaryMembershipTypeEnumEnumMap[instance
          .membershipType]!,
  'role': instance.role,
};

const _$UserMembershipSummaryAccountKindEnumEnumMap = {
  UserMembershipSummaryAccountKindEnum.personal: 'personal',
  UserMembershipSummaryAccountKindEnum.org: 'org',
};

const _$UserMembershipSummaryMembershipTypeEnumEnumMap = {
  UserMembershipSummaryMembershipTypeEnum.individual: 'individual',
  UserMembershipSummaryMembershipTypeEnum.member: 'member',
};
