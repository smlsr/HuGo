// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'integration_decision_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$IntegrationDecisionResponseCWProxy {
  IntegrationDecisionResponse integration(DiscoveredIntegration integration);

  IntegrationDecisionResponse policy(IntegrationDomainPolicy? policy);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDecisionResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDecisionResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDecisionResponse call({
    DiscoveredIntegration integration,
    IntegrationDomainPolicy? policy,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfIntegrationDecisionResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfIntegrationDecisionResponse.copyWith.fieldName(...)`
class _$IntegrationDecisionResponseCWProxyImpl
    implements _$IntegrationDecisionResponseCWProxy {
  const _$IntegrationDecisionResponseCWProxyImpl(this._value);

  final IntegrationDecisionResponse _value;

  @override
  IntegrationDecisionResponse integration(DiscoveredIntegration integration) =>
      this(integration: integration);

  @override
  IntegrationDecisionResponse policy(IntegrationDomainPolicy? policy) =>
      this(policy: policy);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDecisionResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDecisionResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDecisionResponse call({
    Object? integration = const $CopyWithPlaceholder(),
    Object? policy = const $CopyWithPlaceholder(),
  }) {
    return IntegrationDecisionResponse(
      integration: integration == const $CopyWithPlaceholder()
          ? _value.integration
          // ignore: cast_nullable_to_non_nullable
          : integration as DiscoveredIntegration,
      policy: policy == const $CopyWithPlaceholder()
          ? _value.policy
          // ignore: cast_nullable_to_non_nullable
          : policy as IntegrationDomainPolicy?,
    );
  }
}

extension $IntegrationDecisionResponseCopyWith on IntegrationDecisionResponse {
  /// Returns a callable class that can be used as follows: `instanceOfIntegrationDecisionResponse.copyWith(...)` or like so:`instanceOfIntegrationDecisionResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$IntegrationDecisionResponseCWProxy get copyWith =>
      _$IntegrationDecisionResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

IntegrationDecisionResponse _$IntegrationDecisionResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('IntegrationDecisionResponse', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['integration']);
  final val = IntegrationDecisionResponse(
    integration: $checkedConvert(
      'integration',
      (v) => DiscoveredIntegration.fromJson(v as Map<String, dynamic>),
    ),
    policy: $checkedConvert(
      'policy',
      (v) => v == null
          ? null
          : IntegrationDomainPolicy.fromJson(v as Map<String, dynamic>),
    ),
  );
  return val;
});

Map<String, dynamic> _$IntegrationDecisionResponseToJson(
  IntegrationDecisionResponse instance,
) => <String, dynamic>{
  'integration': instance.integration.toJson(),
  'policy': ?instance.policy?.toJson(),
};
