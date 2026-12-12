// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'policy_rule_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PolicyRuleInputCWProxy {
  PolicyRuleInput id(String? id);

  PolicyRuleInput scope(String? scope);

  PolicyRuleInput ruleId(String? ruleId);

  PolicyRuleInput whenCel(String? whenCel);

  PolicyRuleInput then(String? then);

  PolicyRuleInput reason(String? reason);

  PolicyRuleInput grantedOnKindCard(bool? grantedOnKindCard);

  PolicyRuleInput baseVersion(int? baseVersion);

  PolicyRuleInput version(int? version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRuleInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRuleInput(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRuleInput call({
    String? id,
    String? scope,
    String? ruleId,
    String? whenCel,
    String? then,
    String? reason,
    bool? grantedOnKindCard,
    int? baseVersion,
    int? version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPolicyRuleInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPolicyRuleInput.copyWith.fieldName(...)`
class _$PolicyRuleInputCWProxyImpl implements _$PolicyRuleInputCWProxy {
  const _$PolicyRuleInputCWProxyImpl(this._value);

  final PolicyRuleInput _value;

  @override
  PolicyRuleInput id(String? id) => this(id: id);

  @override
  PolicyRuleInput scope(String? scope) => this(scope: scope);

  @override
  PolicyRuleInput ruleId(String? ruleId) => this(ruleId: ruleId);

  @override
  PolicyRuleInput whenCel(String? whenCel) => this(whenCel: whenCel);

  @override
  PolicyRuleInput then(String? then) => this(then: then);

  @override
  PolicyRuleInput reason(String? reason) => this(reason: reason);

  @override
  PolicyRuleInput grantedOnKindCard(bool? grantedOnKindCard) =>
      this(grantedOnKindCard: grantedOnKindCard);

  @override
  PolicyRuleInput baseVersion(int? baseVersion) =>
      this(baseVersion: baseVersion);

  @override
  PolicyRuleInput version(int? version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyRuleInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyRuleInput(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyRuleInput call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? ruleId = const $CopyWithPlaceholder(),
    Object? whenCel = const $CopyWithPlaceholder(),
    Object? then = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? grantedOnKindCard = const $CopyWithPlaceholder(),
    Object? baseVersion = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return PolicyRuleInput(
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
    );
  }
}

extension $PolicyRuleInputCopyWith on PolicyRuleInput {
  /// Returns a callable class that can be used as follows: `instanceOfPolicyRuleInput.copyWith(...)` or like so:`instanceOfPolicyRuleInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PolicyRuleInputCWProxy get copyWith => _$PolicyRuleInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PolicyRuleInput _$PolicyRuleInputFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PolicyRuleInput',
      json,
      ($checkedConvert) {
        final val = PolicyRuleInput(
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
          baseVersion: $checkedConvert(
            'base_version',
            (v) => (v as num?)?.toInt(),
          ),
          version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
        );
        return val;
      },
      fieldKeyMap: const {
        'ruleId': 'rule_id',
        'whenCel': 'when_cel',
        'grantedOnKindCard': 'granted_on_kind_card',
        'baseVersion': 'base_version',
      },
    );

Map<String, dynamic> _$PolicyRuleInputToJson(PolicyRuleInput instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'scope': ?instance.scope,
      'rule_id': ?instance.ruleId,
      'when_cel': ?instance.whenCel,
      'then': ?instance.then,
      'reason': ?instance.reason,
      'granted_on_kind_card': ?instance.grantedOnKindCard,
      'base_version': ?instance.baseVersion,
      'version': ?instance.version,
    };
