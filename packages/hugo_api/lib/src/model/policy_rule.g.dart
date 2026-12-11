// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'policy_rule.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PolicyRuleCWProxy {
  PolicyRule id(String? id);

  PolicyRule scope(String? scope);

  PolicyRule ruleId(String? ruleId);

  PolicyRule whenCel(String? whenCel);

  PolicyRule then(String? then);

  PolicyRule reason(String? reason);

  PolicyRule grantedOnKindCard(bool? grantedOnKindCard);

  PolicyRule version(int? version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRule(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRule(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRule call({
    String? id,
    String? scope,
    String? ruleId,
    String? whenCel,
    String? then,
    String? reason,
    bool? grantedOnKindCard,
    int? version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPolicyRule.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPolicyRule.copyWith.fieldName(...)`
class _$PolicyRuleCWProxyImpl implements _$PolicyRuleCWProxy {
  const _$PolicyRuleCWProxyImpl(this._value);

  final PolicyRule _value;

  @override
  PolicyRule id(String? id) => this(id: id);

  @override
  PolicyRule scope(String? scope) => this(scope: scope);

  @override
  PolicyRule ruleId(String? ruleId) => this(ruleId: ruleId);

  @override
  PolicyRule whenCel(String? whenCel) => this(whenCel: whenCel);

  @override
  PolicyRule then(String? then) => this(then: then);

  @override
  PolicyRule reason(String? reason) => this(reason: reason);

  @override
  PolicyRule grantedOnKindCard(bool? grantedOnKindCard) =>
      this(grantedOnKindCard: grantedOnKindCard);

  @override
  PolicyRule version(int? version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRule(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRule(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRule call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? ruleId = const $CopyWithPlaceholder(),
    Object? whenCel = const $CopyWithPlaceholder(),
    Object? then = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? grantedOnKindCard = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return PolicyRule(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as String?,
      ruleId: ruleId == const $CopyWithPlaceholder()
          ? _value.ruleId
          // ignore: cast_nullable_to_non_nullable
          : ruleId as String?,
      whenCel: whenCel == const $CopyWithPlaceholder()
          ? _value.whenCel
          // ignore: cast_nullable_to_non_nullable
          : whenCel as String?,
      then: then == const $CopyWithPlaceholder()
          ? _value.then
          // ignore: cast_nullable_to_non_nullable
          : then as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      grantedOnKindCard: grantedOnKindCard == const $CopyWithPlaceholder()
          ? _value.grantedOnKindCard
          // ignore: cast_nullable_to_non_nullable
          : grantedOnKindCard as bool?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
    );
  }
}

extension $PolicyRuleCopyWith on PolicyRule {
  /// Returns a callable class that can be used as follows: `instanceOfPolicyRule.copyWith(...)` or like so:`instanceOfPolicyRule.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PolicyRuleCWProxy get copyWith => _$PolicyRuleCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PolicyRule _$PolicyRuleFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PolicyRule',
  json,
  ($checkedConvert) {
    final val = PolicyRule(
      id: $checkedConvert('id', (v) => v as String?),
      scope: $checkedConvert('scope', (v) => v as String?),
      ruleId: $checkedConvert('rule_id', (v) => v as String?),
      whenCel: $checkedConvert('when_cel', (v) => v as String?),
      then: $checkedConvert('then', (v) => v as String?),
      reason: $checkedConvert('reason', (v) => v as String?),
      grantedOnKindCard: $checkedConvert(
        'granted_on_kind_card',
        (v) => v as bool?,
      ),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'ruleId': 'rule_id',
    'whenCel': 'when_cel',
    'grantedOnKindCard': 'granted_on_kind_card',
  },
);

Map<String, dynamic> _$PolicyRuleToJson(PolicyRule instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'scope': ?instance.scope,
      'rule_id': ?instance.ruleId,
      'when_cel': ?instance.whenCel,
      'then': ?instance.then,
      'reason': ?instance.reason,
      'granted_on_kind_card': ?instance.grantedOnKindCard,
      'version': ?instance.version,
    };
