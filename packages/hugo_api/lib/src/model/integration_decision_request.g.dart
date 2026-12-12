// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'integration_decision_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$IntegrationDecisionRequestCWProxy {
  IntegrationDecisionRequest decision(
    IntegrationDecisionRequestDecisionEnum decision,
  );

  IntegrationDecisionRequest reason(String? reason);

  IntegrationDecisionRequest botId(String? botId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDecisionRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDecisionRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDecisionRequest call({
    IntegrationDecisionRequestDecisionEnum decision,
    String? reason,
    String? botId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfIntegrationDecisionRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfIntegrationDecisionRequest.copyWith.fieldName(...)`
class _$IntegrationDecisionRequestCWProxyImpl
    implements _$IntegrationDecisionRequestCWProxy {
  const _$IntegrationDecisionRequestCWProxyImpl(this._value);

  final IntegrationDecisionRequest _value;

  @override
  IntegrationDecisionRequest decision(
    IntegrationDecisionRequestDecisionEnum decision,
  ) => this(decision: decision);

  @override
  IntegrationDecisionRequest reason(String? reason) => this(reason: reason);

  @override
  IntegrationDecisionRequest botId(String? botId) => this(botId: botId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDecisionRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDecisionRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDecisionRequest call({
    Object? decision = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
  }) {
    return IntegrationDecisionRequest(
      decision: decision == const $CopyWithPlaceholder()
          ? _value.decision
          // ignore: cast_nullable_to_non_nullable
          : decision as IntegrationDecisionRequestDecisionEnum,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
    );
  }
}

extension $IntegrationDecisionRequestCopyWith on IntegrationDecisionRequest {
  /// Returns a callable class that can be used as follows: `instanceOfIntegrationDecisionRequest.copyWith(...)` or like so:`instanceOfIntegrationDecisionRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$IntegrationDecisionRequestCWProxy get copyWith =>
      _$IntegrationDecisionRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

IntegrationDecisionRequest _$IntegrationDecisionRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('IntegrationDecisionRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['decision']);
  final val = IntegrationDecisionRequest(
    decision: $checkedConvert(
      'decision',
      (v) => $enumDecode(_$IntegrationDecisionRequestDecisionEnumEnumMap, v),
    ),
    reason: $checkedConvert('reason', (v) => v as String?),
    botId: $checkedConvert('bot_id', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'botId': 'bot_id'});

Map<String, dynamic> _$IntegrationDecisionRequestToJson(
  IntegrationDecisionRequest instance,
) => <String, dynamic>{
  'decision':
      _$IntegrationDecisionRequestDecisionEnumEnumMap[instance.decision]!,
  'reason': ?instance.reason,
  'bot_id': ?instance.botId,
};

const _$IntegrationDecisionRequestDecisionEnumEnumMap = {
  IntegrationDecisionRequestDecisionEnum.approve: 'approve',
  IntegrationDecisionRequestDecisionEnum.deny: 'deny',
  IntegrationDecisionRequestDecisionEnum.denyAndForceBrowser:
      'deny_and_force_browser',
};
