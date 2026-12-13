// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_policy_rule.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcasePolicyRuleCWProxy {
  ShowcasePolicyRule ruleId(String ruleId);

  ShowcasePolicyRule bot(String bot);

  ShowcasePolicyRule whenCel(String whenCel);

  ShowcasePolicyRule then(String then);

  ShowcasePolicyRule reason(String reason);

  ShowcasePolicyRule grantedOnKindCard(bool? grantedOnKindCard);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePolicyRule(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePolicyRule(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePolicyRule call({
    String ruleId,
    String bot,
    String whenCel,
    String then,
    String reason,
    bool? grantedOnKindCard,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcasePolicyRule.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcasePolicyRule.copyWith.fieldName(...)`
class _$ShowcasePolicyRuleCWProxyImpl implements _$ShowcasePolicyRuleCWProxy {
  const _$ShowcasePolicyRuleCWProxyImpl(this._value);

  final ShowcasePolicyRule _value;

  @override
  ShowcasePolicyRule ruleId(String ruleId) => this(ruleId: ruleId);

  @override
  ShowcasePolicyRule bot(String bot) => this(bot: bot);

  @override
  ShowcasePolicyRule whenCel(String whenCel) => this(whenCel: whenCel);

  @override
  ShowcasePolicyRule then(String then) => this(then: then);

  @override
  ShowcasePolicyRule reason(String reason) => this(reason: reason);

  @override
  ShowcasePolicyRule grantedOnKindCard(bool? grantedOnKindCard) =>
      this(grantedOnKindCard: grantedOnKindCard);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePolicyRule(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePolicyRule(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePolicyRule call({
    Object? ruleId = const $CopyWithPlaceholder(),
    Object? bot = const $CopyWithPlaceholder(),
    Object? whenCel = const $CopyWithPlaceholder(),
    Object? then = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? grantedOnKindCard = const $CopyWithPlaceholder(),
  }) {
    return ShowcasePolicyRule(
      ruleId: ruleId == const $CopyWithPlaceholder()
          ? _value.ruleId
          // ignore: cast_nullable_to_non_nullable
          : ruleId as String,
      bot: bot == const $CopyWithPlaceholder()
          ? _value.bot
          // ignore: cast_nullable_to_non_nullable
          : bot as String,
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
          : reason as String,
      grantedOnKindCard: grantedOnKindCard == const $CopyWithPlaceholder()
          ? _value.grantedOnKindCard
          // ignore: cast_nullable_to_non_nullable
          : grantedOnKindCard as bool?,
    );
  }
}

extension $ShowcasePolicyRuleCopyWith on ShowcasePolicyRule {
  /// Returns a callable class that can be used as follows: `instanceOfShowcasePolicyRule.copyWith(...)` or like so:`instanceOfShowcasePolicyRule.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcasePolicyRuleCWProxy get copyWith =>
      _$ShowcasePolicyRuleCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcasePolicyRule _$ShowcasePolicyRuleFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ShowcasePolicyRule',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['rule_id', 'bot', 'when_cel', 'then', 'reason'],
        );
        final val = ShowcasePolicyRule(
          ruleId: $checkedConvert('rule_id', (v) => v as String),
          bot: $checkedConvert('bot', (v) => v as String),
          whenCel: $checkedConvert('when_cel', (v) => v as String),
          then: $checkedConvert('then', (v) => v as String),
          reason: $checkedConvert('reason', (v) => v as String),
          grantedOnKindCard: $checkedConvert(
            'granted_on_kind_card',
            (v) => v as bool?,
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'ruleId': 'rule_id',
        'whenCel': 'when_cel',
        'grantedOnKindCard': 'granted_on_kind_card',
      },
    );

Map<String, dynamic> _$ShowcasePolicyRuleToJson(ShowcasePolicyRule instance) =>
    <String, dynamic>{
      'rule_id': instance.ruleId,
      'bot': instance.bot,
      'when_cel': instance.whenCel,
      'then': instance.then,
      'reason': instance.reason,
      'granted_on_kind_card': ?instance.grantedOnKindCard,
    };
