// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'policy_rules_put_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PolicyRulesPutResultCWProxy {
  PolicyRulesPutResult id(String? id);

  PolicyRulesPutResult scope(String? scope);

  PolicyRulesPutResult ruleId(String? ruleId);

  PolicyRulesPutResult whenCel(String? whenCel);

  PolicyRulesPutResult then(String? then);

  PolicyRulesPutResult reason(String? reason);

  PolicyRulesPutResult grantedOnKindCard(bool? grantedOnKindCard);

  PolicyRulesPutResult version(int? version);

  PolicyRulesPutResult items(List<PolicyRule>? items);

  PolicyRulesPutResult commandIds(List<String>? commandIds);

  PolicyRulesPutResult queued(bool? queued);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRulesPutResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRulesPutResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRulesPutResult call({
    String? id,
    String? scope,
    String? ruleId,
    String? whenCel,
    String? then,
    String? reason,
    bool? grantedOnKindCard,
    int? version,
    List<PolicyRule>? items,
    List<String>? commandIds,
    bool? queued,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPolicyRulesPutResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPolicyRulesPutResult.copyWith.fieldName(...)`
class _$PolicyRulesPutResultCWProxyImpl
    implements _$PolicyRulesPutResultCWProxy {
  const _$PolicyRulesPutResultCWProxyImpl(this._value);

  final PolicyRulesPutResult _value;

  @override
  PolicyRulesPutResult id(String? id) => this(id: id);

  @override
  PolicyRulesPutResult scope(String? scope) => this(scope: scope);

  @override
  PolicyRulesPutResult ruleId(String? ruleId) => this(ruleId: ruleId);

  @override
  PolicyRulesPutResult whenCel(String? whenCel) => this(whenCel: whenCel);

  @override
  PolicyRulesPutResult then(String? then) => this(then: then);

  @override
  PolicyRulesPutResult reason(String? reason) => this(reason: reason);

  @override
  PolicyRulesPutResult grantedOnKindCard(bool? grantedOnKindCard) =>
      this(grantedOnKindCard: grantedOnKindCard);

  @override
  PolicyRulesPutResult version(int? version) => this(version: version);

  @override
  PolicyRulesPutResult items(List<PolicyRule>? items) => this(items: items);

  @override
  PolicyRulesPutResult commandIds(List<String>? commandIds) =>
      this(commandIds: commandIds);

  @override
  PolicyRulesPutResult queued(bool? queued) => this(queued: queued);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRulesPutResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRulesPutResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRulesPutResult call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? ruleId = const $CopyWithPlaceholder(),
    Object? whenCel = const $CopyWithPlaceholder(),
    Object? then = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? grantedOnKindCard = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
    Object? commandIds = const $CopyWithPlaceholder(),
    Object? queued = const $CopyWithPlaceholder(),
  }) {
    return PolicyRulesPutResult(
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
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PolicyRule>?,
      commandIds: commandIds == const $CopyWithPlaceholder()
          ? _value.commandIds
          // ignore: cast_nullable_to_non_nullable
          : commandIds as List<String>?,
      queued: queued == const $CopyWithPlaceholder()
          ? _value.queued
          // ignore: cast_nullable_to_non_nullable
          : queued as bool?,
    );
  }
}

extension $PolicyRulesPutResultCopyWith on PolicyRulesPutResult {
  /// Returns a callable class that can be used as follows: `instanceOfPolicyRulesPutResult.copyWith(...)` or like so:`instanceOfPolicyRulesPutResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PolicyRulesPutResultCWProxy get copyWith =>
      _$PolicyRulesPutResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PolicyRulesPutResult _$PolicyRulesPutResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PolicyRulesPutResult',
  json,
  ($checkedConvert) {
    final val = PolicyRulesPutResult(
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
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>?)
            ?.map((e) => PolicyRule.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      commandIds: $checkedConvert(
        'command_ids',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      queued: $checkedConvert('queued', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'ruleId': 'rule_id',
    'whenCel': 'when_cel',
    'grantedOnKindCard': 'granted_on_kind_card',
    'commandIds': 'command_ids',
  },
);

Map<String, dynamic> _$PolicyRulesPutResultToJson(
  PolicyRulesPutResult instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'scope': ?instance.scope,
  'rule_id': ?instance.ruleId,
  'when_cel': ?instance.whenCel,
  'then': ?instance.then,
  'reason': ?instance.reason,
  'granted_on_kind_card': ?instance.grantedOnKindCard,
  'version': ?instance.version,
  'items': ?instance.items?.map((e) => e.toJson()).toList(),
  'command_ids': ?instance.commandIds,
  'queued': ?instance.queued,
};
