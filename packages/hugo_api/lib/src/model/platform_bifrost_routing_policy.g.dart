// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_routing_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostRoutingPolicyCWProxy {
  PlatformBifrostRoutingPolicy defaultProvider(String? defaultProvider);

  PlatformBifrostRoutingPolicy fallbackOrder(List<String>? fallbackOrder);

  PlatformBifrostRoutingPolicy circuitBreaker(
    PlatformBifrostCircuitBreaker? circuitBreaker,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostRoutingPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostRoutingPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostRoutingPolicy call({
    String? defaultProvider,
    List<String>? fallbackOrder,
    PlatformBifrostCircuitBreaker? circuitBreaker,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostRoutingPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostRoutingPolicy.copyWith.fieldName(...)`
class _$PlatformBifrostRoutingPolicyCWProxyImpl
    implements _$PlatformBifrostRoutingPolicyCWProxy {
  const _$PlatformBifrostRoutingPolicyCWProxyImpl(this._value);

  final PlatformBifrostRoutingPolicy _value;

  @override
  PlatformBifrostRoutingPolicy defaultProvider(String? defaultProvider) =>
      this(defaultProvider: defaultProvider);

  @override
  PlatformBifrostRoutingPolicy fallbackOrder(List<String>? fallbackOrder) =>
      this(fallbackOrder: fallbackOrder);

  @override
  PlatformBifrostRoutingPolicy circuitBreaker(
    PlatformBifrostCircuitBreaker? circuitBreaker,
  ) => this(circuitBreaker: circuitBreaker);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostRoutingPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostRoutingPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostRoutingPolicy call({
    Object? defaultProvider = const $CopyWithPlaceholder(),
    Object? fallbackOrder = const $CopyWithPlaceholder(),
    Object? circuitBreaker = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostRoutingPolicy(
      defaultProvider: defaultProvider == const $CopyWithPlaceholder()
          ? _value.defaultProvider
          // ignore: cast_nullable_to_non_nullable
          : defaultProvider as String?,
      fallbackOrder: fallbackOrder == const $CopyWithPlaceholder()
          ? _value.fallbackOrder
          // ignore: cast_nullable_to_non_nullable
          : fallbackOrder as List<String>?,
      circuitBreaker: circuitBreaker == const $CopyWithPlaceholder()
          ? _value.circuitBreaker
          // ignore: cast_nullable_to_non_nullable
          : circuitBreaker as PlatformBifrostCircuitBreaker?,
    );
  }
}

extension $PlatformBifrostRoutingPolicyCopyWith
    on PlatformBifrostRoutingPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostRoutingPolicy.copyWith(...)` or like so:`instanceOfPlatformBifrostRoutingPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostRoutingPolicyCWProxy get copyWith =>
      _$PlatformBifrostRoutingPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostRoutingPolicy _$PlatformBifrostRoutingPolicyFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostRoutingPolicy',
  json,
  ($checkedConvert) {
    final val = PlatformBifrostRoutingPolicy(
      defaultProvider: $checkedConvert('default_provider', (v) => v as String?),
      fallbackOrder: $checkedConvert(
        'fallback_order',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      circuitBreaker: $checkedConvert(
        'circuit_breaker',
        (v) => v == null
            ? null
            : PlatformBifrostCircuitBreaker.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'defaultProvider': 'default_provider',
    'fallbackOrder': 'fallback_order',
    'circuitBreaker': 'circuit_breaker',
  },
);

Map<String, dynamic> _$PlatformBifrostRoutingPolicyToJson(
  PlatformBifrostRoutingPolicy instance,
) => <String, dynamic>{
  'default_provider': ?instance.defaultProvider,
  'fallback_order': ?instance.fallbackOrder,
  'circuit_breaker': ?instance.circuitBreaker?.toJson(),
};
