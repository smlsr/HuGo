// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'policy_test_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PolicyTestInputCWProxy {
  PolicyTestInput action(PolicyTestAction? action);

  PolicyTestInput rules(List<PolicyRuleInput>? rules);

  PolicyTestInput includeStored(bool? includeStored);

  PolicyTestInput mode(String? mode);

  PolicyTestInput deviceId(String? deviceId);

  PolicyTestInput forward(bool? forward);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyTestInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyTestInput(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyTestInput call({
    PolicyTestAction? action,
    List<PolicyRuleInput>? rules,
    bool? includeStored,
    String? mode,
    String? deviceId,
    bool? forward,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPolicyTestInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPolicyTestInput.copyWith.fieldName(...)`
class _$PolicyTestInputCWProxyImpl implements _$PolicyTestInputCWProxy {
  const _$PolicyTestInputCWProxyImpl(this._value);

  final PolicyTestInput _value;

  @override
  PolicyTestInput action(PolicyTestAction? action) => this(action: action);

  @override
  PolicyTestInput rules(List<PolicyRuleInput>? rules) => this(rules: rules);

  @override
  PolicyTestInput includeStored(bool? includeStored) =>
      this(includeStored: includeStored);

  @override
  PolicyTestInput mode(String? mode) => this(mode: mode);

  @override
  PolicyTestInput deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  PolicyTestInput forward(bool? forward) => this(forward: forward);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyTestInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyTestInput(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyTestInput call({
    Object? action = const $CopyWithPlaceholder(),
    Object? rules = const $CopyWithPlaceholder(),
    Object? includeStored = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? forward = const $CopyWithPlaceholder(),
  }) {
    return PolicyTestInput(
      action: action == const $CopyWithPlaceholder()
          ? _value.action
          // ignore: cast_nullable_to_non_nullable
          : action as PolicyTestAction?,
      rules: rules == const $CopyWithPlaceholder()
          ? _value.rules
          // ignore: cast_nullable_to_non_nullable
          : rules as List<PolicyRuleInput>?,
      includeStored: includeStored == const $CopyWithPlaceholder()
          ? _value.includeStored
          // ignore: cast_nullable_to_non_nullable
          : includeStored as bool?,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      forward: forward == const $CopyWithPlaceholder()
          ? _value.forward
          // ignore: cast_nullable_to_non_nullable
          : forward as bool?,
    );
  }
}

extension $PolicyTestInputCopyWith on PolicyTestInput {
  /// Returns a callable class that can be used as follows: `instanceOfPolicyTestInput.copyWith(...)` or like so:`instanceOfPolicyTestInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PolicyTestInputCWProxy get copyWith => _$PolicyTestInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PolicyTestInput _$PolicyTestInputFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PolicyTestInput',
      json,
      ($checkedConvert) {
        final val = PolicyTestInput(
          action: $checkedConvert(
            'action',
            (v) => v == null
                ? null
                : PolicyTestAction.fromJson(v as Map<String, dynamic>),
          ),
          rules: $checkedConvert(
            'rules',
            (v) => (v as List<dynamic>?)
                ?.map(
                  (e) => PolicyRuleInput.fromJson(e as Map<String, dynamic>),
                )
                .toList(),
          ),
          includeStored: $checkedConvert('include_stored', (v) => v as bool?),
          mode: $checkedConvert('mode', (v) => v as String?),
          deviceId: $checkedConvert('device_id', (v) => v as String?),
          forward: $checkedConvert('forward', (v) => v as bool?),
        );
        return val;
      },
      fieldKeyMap: const {
        'includeStored': 'include_stored',
        'deviceId': 'device_id',
      },
    );

Map<String, dynamic> _$PolicyTestInputToJson(PolicyTestInput instance) =>
    <String, dynamic>{
      'action': ?instance.action?.toJson(),
      'rules': ?instance.rules?.map((e) => e.toJson()).toList(),
      'include_stored': ?instance.includeStored,
      'mode': ?instance.mode,
      'device_id': ?instance.deviceId,
      'forward': ?instance.forward,
    };
