// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'policy_rules_put_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PolicyRulesPutInputCWProxy {
  PolicyRulesPutInput id(String? id);

  PolicyRulesPutInput scope(String? scope);

  PolicyRulesPutInput ruleId(String? ruleId);

  PolicyRulesPutInput whenCel(String? whenCel);

  PolicyRulesPutInput then(String? then);

  PolicyRulesPutInput reason(String? reason);

  PolicyRulesPutInput grantedOnKindCard(bool? grantedOnKindCard);

  PolicyRulesPutInput baseVersion(int? baseVersion);

  PolicyRulesPutInput version(int? version);

  PolicyRulesPutInput deviceId(String? deviceId);

  PolicyRulesPutInput rules(List<PolicyRuleInput>? rules);

  PolicyRulesPutInput deleteIds(List<String>? deleteIds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRulesPutInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRulesPutInput(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRulesPutInput call({
    String? id,
    String? scope,
    String? ruleId,
    String? whenCel,
    String? then,
    String? reason,
    bool? grantedOnKindCard,
    int? baseVersion,
    int? version,
    String? deviceId,
    List<PolicyRuleInput>? rules,
    List<String>? deleteIds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPolicyRulesPutInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPolicyRulesPutInput.copyWith.fieldName(...)`
class _$PolicyRulesPutInputCWProxyImpl implements _$PolicyRulesPutInputCWProxy {
  const _$PolicyRulesPutInputCWProxyImpl(this._value);

  final PolicyRulesPutInput _value;

  @override
  PolicyRulesPutInput id(String? id) => this(id: id);

  @override
  PolicyRulesPutInput scope(String? scope) => this(scope: scope);

  @override
  PolicyRulesPutInput ruleId(String? ruleId) => this(ruleId: ruleId);

  @override
  PolicyRulesPutInput whenCel(String? whenCel) => this(whenCel: whenCel);

  @override
  PolicyRulesPutInput then(String? then) => this(then: then);

  @override
  PolicyRulesPutInput reason(String? reason) => this(reason: reason);

  @override
  PolicyRulesPutInput grantedOnKindCard(bool? grantedOnKindCard) =>
      this(grantedOnKindCard: grantedOnKindCard);

  @override
  PolicyRulesPutInput baseVersion(int? baseVersion) =>
      this(baseVersion: baseVersion);

  @override
  PolicyRulesPutInput version(int? version) => this(version: version);

  @override
  PolicyRulesPutInput deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  PolicyRulesPutInput rules(List<PolicyRuleInput>? rules) => this(rules: rules);

  @override
  PolicyRulesPutInput deleteIds(List<String>? deleteIds) =>
      this(deleteIds: deleteIds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRulesPutInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRulesPutInput(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRulesPutInput call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? ruleId = const $CopyWithPlaceholder(),
    Object? whenCel = const $CopyWithPlaceholder(),
    Object? then = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? grantedOnKindCard = const $CopyWithPlaceholder(),
    Object? baseVersion = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? rules = const $CopyWithPlaceholder(),
    Object? deleteIds = const $CopyWithPlaceholder(),
  }) {
    return PolicyRulesPutInput(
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
      baseVersion: baseVersion == const $CopyWithPlaceholder()
          ? _value.baseVersion
          // ignore: cast_nullable_to_non_nullable
          : baseVersion as int?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      rules: rules == const $CopyWithPlaceholder()
          ? _value.rules
          // ignore: cast_nullable_to_non_nullable
          : rules as List<PolicyRuleInput>?,
      deleteIds: deleteIds == const $CopyWithPlaceholder()
          ? _value.deleteIds
          // ignore: cast_nullable_to_non_nullable
          : deleteIds as List<String>?,
    );
  }
}

extension $PolicyRulesPutInputCopyWith on PolicyRulesPutInput {
  /// Returns a callable class that can be used as follows: `instanceOfPolicyRulesPutInput.copyWith(...)` or like so:`instanceOfPolicyRulesPutInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PolicyRulesPutInputCWProxy get copyWith =>
      _$PolicyRulesPutInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PolicyRulesPutInput _$PolicyRulesPutInputFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PolicyRulesPutInput',
  json,
  ($checkedConvert) {
    final val = PolicyRulesPutInput(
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
      baseVersion: $checkedConvert('base_version', (v) => (v as num?)?.toInt()),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      rules: $checkedConvert(
        'rules',
        (v) => (v as List<dynamic>?)
            ?.map((e) => PolicyRuleInput.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      deleteIds: $checkedConvert(
        'delete_ids',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'ruleId': 'rule_id',
    'whenCel': 'when_cel',
    'grantedOnKindCard': 'granted_on_kind_card',
    'baseVersion': 'base_version',
    'deviceId': 'device_id',
    'deleteIds': 'delete_ids',
  },
);

Map<String, dynamic> _$PolicyRulesPutInputToJson(
  PolicyRulesPutInput instance,
) => <String, dynamic>{
  'id': ?instance.id,
  'scope': ?instance.scope,
  'rule_id': ?instance.ruleId,
  'when_cel': ?instance.whenCel,
  'then': ?instance.then,
  'reason': ?instance.reason,
  'granted_on_kind_card': ?instance.grantedOnKindCard,
  'base_version': ?instance.baseVersion,
  'version': ?instance.version,
  'device_id': ?instance.deviceId,
  'rules': ?instance.rules?.map((e) => e.toJson()).toList(),
  'delete_ids': ?instance.deleteIds,
};
