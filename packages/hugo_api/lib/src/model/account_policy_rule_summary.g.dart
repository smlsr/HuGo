// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'account_policy_rule_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AccountPolicyRuleSummaryCWProxy {
  AccountPolicyRuleSummary id(String id);

  AccountPolicyRuleSummary scope(String scope);

  AccountPolicyRuleSummary ruleId(String ruleId);

  AccountPolicyRuleSummary whenCel(String whenCel);

  AccountPolicyRuleSummary then(String then);

  AccountPolicyRuleSummary reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountPolicyRuleSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountPolicyRuleSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountPolicyRuleSummary call({
    String id,
    String scope,
    String ruleId,
    String whenCel,
    String then,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAccountPolicyRuleSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAccountPolicyRuleSummary.copyWith.fieldName(...)`
class _$AccountPolicyRuleSummaryCWProxyImpl
    implements _$AccountPolicyRuleSummaryCWProxy {
  const _$AccountPolicyRuleSummaryCWProxyImpl(this._value);

  final AccountPolicyRuleSummary _value;

  @override
  AccountPolicyRuleSummary id(String id) => this(id: id);

  @override
  AccountPolicyRuleSummary scope(String scope) => this(scope: scope);

  @override
  AccountPolicyRuleSummary ruleId(String ruleId) => this(ruleId: ruleId);

  @override
  AccountPolicyRuleSummary whenCel(String whenCel) => this(whenCel: whenCel);

  @override
  AccountPolicyRuleSummary then(String then) => this(then: then);

  @override
  AccountPolicyRuleSummary reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountPolicyRuleSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountPolicyRuleSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountPolicyRuleSummary call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? ruleId = const $CopyWithPlaceholder(),
    Object? whenCel = const $CopyWithPlaceholder(),
    Object? then = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return AccountPolicyRuleSummary(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as String,
      ruleId: ruleId == const $CopyWithPlaceholder()
          ? _value.ruleId
          // ignore: cast_nullable_to_non_nullable
          : ruleId as String,
      whenCel: whenCel == const $CopyWithPlaceholder()
          ? _value.whenCel
          // ignore: cast_nullable_to_non_nullable
          : whenCel as String,
      then: then == const $CopyWithPlaceholder()
          ? _value.then
          // ignore: cast_nullable_to_non_nullable
          : then as String,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $AccountPolicyRuleSummaryCopyWith on AccountPolicyRuleSummary {
  /// Returns a callable class that can be used as follows: `instanceOfAccountPolicyRuleSummary.copyWith(...)` or like so:`instanceOfAccountPolicyRuleSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AccountPolicyRuleSummaryCWProxy get copyWith =>
      _$AccountPolicyRuleSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AccountPolicyRuleSummary _$AccountPolicyRuleSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AccountPolicyRuleSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['id', 'scope', 'rule_id', 'when_cel', 'then'],
    );
    final val = AccountPolicyRuleSummary(
      id: $checkedConvert('id', (v) => v as String),
      scope: $checkedConvert('scope', (v) => v as String),
      ruleId: $checkedConvert('rule_id', (v) => v as String),
      whenCel: $checkedConvert('when_cel', (v) => v as String),
      then: $checkedConvert('then', (v) => v as String),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'ruleId': 'rule_id', 'whenCel': 'when_cel'},
);

Map<String, dynamic> _$AccountPolicyRuleSummaryToJson(
  AccountPolicyRuleSummary instance,
) => <String, dynamic>{
  'id': instance.id,
  'scope': instance.scope,
  'rule_id': instance.ruleId,
  'when_cel': instance.whenCel,
  'then': instance.then,
  'reason': ?instance.reason,
};
