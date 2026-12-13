// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'account_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AccountSummaryCWProxy {
  AccountSummary account(Account account);

  AccountSummary accountKind(AccountSummaryAccountKindEnum accountKind);

  AccountSummary membershipType(
    AccountSummaryMembershipTypeEnum membershipType,
  );

  AccountSummary memberCount(int memberCount);

  AccountSummary botCount(int botCount);

  AccountSummary channelCount(int channelCount);

  AccountSummary connectorCount(int connectorCount);

  AccountSummary ruleCount(int ruleCount);

  AccountSummary sharedBots(List<AccountResourceBot> sharedBots);

  AccountSummary policyRules(List<AccountPolicyRuleSummary> policyRules);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountSummary call({
    Account account,
    AccountSummaryAccountKindEnum accountKind,
    AccountSummaryMembershipTypeEnum membershipType,
    int memberCount,
    int botCount,
    int channelCount,
    int connectorCount,
    int ruleCount,
    List<AccountResourceBot> sharedBots,
    List<AccountPolicyRuleSummary> policyRules,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAccountSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAccountSummary.copyWith.fieldName(...)`
class _$AccountSummaryCWProxyImpl implements _$AccountSummaryCWProxy {
  const _$AccountSummaryCWProxyImpl(this._value);

  final AccountSummary _value;

  @override
  AccountSummary account(Account account) => this(account: account);

  @override
  AccountSummary accountKind(AccountSummaryAccountKindEnum accountKind) =>
      this(accountKind: accountKind);

  @override
  AccountSummary membershipType(
    AccountSummaryMembershipTypeEnum membershipType,
  ) => this(membershipType: membershipType);

  @override
  AccountSummary memberCount(int memberCount) => this(memberCount: memberCount);

  @override
  AccountSummary botCount(int botCount) => this(botCount: botCount);

  @override
  AccountSummary channelCount(int channelCount) =>
      this(channelCount: channelCount);

  @override
  AccountSummary connectorCount(int connectorCount) =>
      this(connectorCount: connectorCount);

  @override
  AccountSummary ruleCount(int ruleCount) => this(ruleCount: ruleCount);

  @override
  AccountSummary sharedBots(List<AccountResourceBot> sharedBots) =>
      this(sharedBots: sharedBots);

  @override
  AccountSummary policyRules(List<AccountPolicyRuleSummary> policyRules) =>
      this(policyRules: policyRules);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountSummary call({
    Object? account = const $CopyWithPlaceholder(),
    Object? accountKind = const $CopyWithPlaceholder(),
    Object? membershipType = const $CopyWithPlaceholder(),
    Object? memberCount = const $CopyWithPlaceholder(),
    Object? botCount = const $CopyWithPlaceholder(),
    Object? channelCount = const $CopyWithPlaceholder(),
    Object? connectorCount = const $CopyWithPlaceholder(),
    Object? ruleCount = const $CopyWithPlaceholder(),
    Object? sharedBots = const $CopyWithPlaceholder(),
    Object? policyRules = const $CopyWithPlaceholder(),
  }) {
    return AccountSummary(
      account: account == const $CopyWithPlaceholder()
          ? _value.account
          // ignore: cast_nullable_to_non_nullable
          : account as Account,
      accountKind: accountKind == const $CopyWithPlaceholder()
          ? _value.accountKind
          // ignore: cast_nullable_to_non_nullable
          : accountKind as AccountSummaryAccountKindEnum,
      membershipType: membershipType == const $CopyWithPlaceholder()
          ? _value.membershipType
          // ignore: cast_nullable_to_non_nullable
          : membershipType as AccountSummaryMembershipTypeEnum,
      memberCount: memberCount == const $CopyWithPlaceholder()
          ? _value.memberCount
          // ignore: cast_nullable_to_non_nullable
          : memberCount as int,
      botCount: botCount == const $CopyWithPlaceholder()
          ? _value.botCount
          // ignore: cast_nullable_to_non_nullable
          : botCount as int,
      channelCount: channelCount == const $CopyWithPlaceholder()
          ? _value.channelCount
          // ignore: cast_nullable_to_non_nullable
          : channelCount as int,
      connectorCount: connectorCount == const $CopyWithPlaceholder()
          ? _value.connectorCount
          // ignore: cast_nullable_to_non_nullable
          : connectorCount as int,
      ruleCount: ruleCount == const $CopyWithPlaceholder()
          ? _value.ruleCount
          // ignore: cast_nullable_to_non_nullable
          : ruleCount as int,
      sharedBots: sharedBots == const $CopyWithPlaceholder()
          ? _value.sharedBots
          // ignore: cast_nullable_to_non_nullable
          : sharedBots as List<AccountResourceBot>,
      policyRules: policyRules == const $CopyWithPlaceholder()
          ? _value.policyRules
          // ignore: cast_nullable_to_non_nullable
          : policyRules as List<AccountPolicyRuleSummary>,
    );
  }
}

extension $AccountSummaryCopyWith on AccountSummary {
  /// Returns a callable class that can be used as follows: `instanceOfAccountSummary.copyWith(...)` or like so:`instanceOfAccountSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AccountSummaryCWProxy get copyWith => _$AccountSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AccountSummary _$AccountSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AccountSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'account',
        'account_kind',
        'membership_type',
        'member_count',
        'bot_count',
        'channel_count',
        'connector_count',
        'rule_count',
        'shared_bots',
        'policy_rules',
      ],
    );
    final val = AccountSummary(
      account: $checkedConvert(
        'account',
        (v) => Account.fromJson(v as Map<String, dynamic>),
      ),
      accountKind: $checkedConvert(
        'account_kind',
        (v) => $enumDecode(_$AccountSummaryAccountKindEnumEnumMap, v),
      ),
      membershipType: $checkedConvert(
        'membership_type',
        (v) => $enumDecode(_$AccountSummaryMembershipTypeEnumEnumMap, v),
      ),
      memberCount: $checkedConvert('member_count', (v) => (v as num).toInt()),
      botCount: $checkedConvert('bot_count', (v) => (v as num).toInt()),
      channelCount: $checkedConvert('channel_count', (v) => (v as num).toInt()),
      connectorCount: $checkedConvert(
        'connector_count',
        (v) => (v as num).toInt(),
      ),
      ruleCount: $checkedConvert('rule_count', (v) => (v as num).toInt()),
      sharedBots: $checkedConvert(
        'shared_bots',
        (v) => (v as List<dynamic>)
            .map((e) => AccountResourceBot.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      policyRules: $checkedConvert(
        'policy_rules',
        (v) => (v as List<dynamic>)
            .map(
              (e) =>
                  AccountPolicyRuleSummary.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountKind': 'account_kind',
    'membershipType': 'membership_type',
    'memberCount': 'member_count',
    'botCount': 'bot_count',
    'channelCount': 'channel_count',
    'connectorCount': 'connector_count',
    'ruleCount': 'rule_count',
    'sharedBots': 'shared_bots',
    'policyRules': 'policy_rules',
  },
);

Map<String, dynamic> _$AccountSummaryToJson(
  AccountSummary instance,
) => <String, dynamic>{
  'account': instance.account.toJson(),
  'account_kind': _$AccountSummaryAccountKindEnumEnumMap[instance.accountKind]!,
  'membership_type':
      _$AccountSummaryMembershipTypeEnumEnumMap[instance.membershipType]!,
  'member_count': instance.memberCount,
  'bot_count': instance.botCount,
  'channel_count': instance.channelCount,
  'connector_count': instance.connectorCount,
  'rule_count': instance.ruleCount,
  'shared_bots': instance.sharedBots.map((e) => e.toJson()).toList(),
  'policy_rules': instance.policyRules.map((e) => e.toJson()).toList(),
};

const _$AccountSummaryAccountKindEnumEnumMap = {
  AccountSummaryAccountKindEnum.personal: 'personal',
  AccountSummaryAccountKindEnum.org: 'org',
};

const _$AccountSummaryMembershipTypeEnumEnumMap = {
  AccountSummaryMembershipTypeEnum.individual: 'individual',
  AccountSummaryMembershipTypeEnum.member: 'member',
};
