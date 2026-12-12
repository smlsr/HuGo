// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'integration_discover_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$IntegrationDiscoverResponseCWProxy {
  IntegrationDiscoverResponse domain(String domain);

  IntegrationDiscoverResponse routingMode(
    IntegrationDiscoverResponseRoutingModeEnum routingMode,
  );

  IntegrationDiscoverResponse autoInstall(bool autoInstall);

  IntegrationDiscoverResponse policyReason(String? policyReason);

  IntegrationDiscoverResponse items(List<DiscoveredIntegration> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDiscoverResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDiscoverResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDiscoverResponse call({
    String domain,
    IntegrationDiscoverResponseRoutingModeEnum routingMode,
    bool autoInstall,
    String? policyReason,
    List<DiscoveredIntegration> items,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfIntegrationDiscoverResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfIntegrationDiscoverResponse.copyWith.fieldName(...)`
class _$IntegrationDiscoverResponseCWProxyImpl
    implements _$IntegrationDiscoverResponseCWProxy {
  const _$IntegrationDiscoverResponseCWProxyImpl(this._value);

  final IntegrationDiscoverResponse _value;

  @override
  IntegrationDiscoverResponse domain(String domain) => this(domain: domain);

  @override
  IntegrationDiscoverResponse routingMode(
    IntegrationDiscoverResponseRoutingModeEnum routingMode,
  ) => this(routingMode: routingMode);

  @override
  IntegrationDiscoverResponse autoInstall(bool autoInstall) =>
      this(autoInstall: autoInstall);

  @override
  IntegrationDiscoverResponse policyReason(String? policyReason) =>
      this(policyReason: policyReason);

  @override
  IntegrationDiscoverResponse items(List<DiscoveredIntegration> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDiscoverResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDiscoverResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDiscoverResponse call({
    Object? domain = const $CopyWithPlaceholder(),
    Object? routingMode = const $CopyWithPlaceholder(),
    Object? autoInstall = const $CopyWithPlaceholder(),
    Object? policyReason = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return IntegrationDiscoverResponse(
      domain: domain == const $CopyWithPlaceholder()
          ? _value.domain
          // ignore: cast_nullable_to_non_nullable
          : domain as String,
      routingMode: routingMode == const $CopyWithPlaceholder()
          ? _value.routingMode
          // ignore: cast_nullable_to_non_nullable
          : routingMode as IntegrationDiscoverResponseRoutingModeEnum,
      autoInstall: autoInstall == const $CopyWithPlaceholder()
          ? _value.autoInstall
          // ignore: cast_nullable_to_non_nullable
          : autoInstall as bool,
      policyReason: policyReason == const $CopyWithPlaceholder()
          ? _value.policyReason
          // ignore: cast_nullable_to_non_nullable
          : policyReason as String?,
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<DiscoveredIntegration>,
    );
  }
}

extension $IntegrationDiscoverResponseCopyWith on IntegrationDiscoverResponse {
  /// Returns a callable class that can be used as follows: `instanceOfIntegrationDiscoverResponse.copyWith(...)` or like so:`instanceOfIntegrationDiscoverResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$IntegrationDiscoverResponseCWProxy get copyWith =>
      _$IntegrationDiscoverResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

IntegrationDiscoverResponse _$IntegrationDiscoverResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'IntegrationDiscoverResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['domain', 'routing_mode', 'auto_install', 'items'],
    );
    final val = IntegrationDiscoverResponse(
      domain: $checkedConvert('domain', (v) => v as String),
      routingMode: $checkedConvert(
        'routing_mode',
        (v) =>
            $enumDecode(_$IntegrationDiscoverResponseRoutingModeEnumEnumMap, v),
      ),
      autoInstall: $checkedConvert('auto_install', (v) => v as bool),
      policyReason: $checkedConvert('policy_reason', (v) => v as String?),
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map(
              (e) => DiscoveredIntegration.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'routingMode': 'routing_mode',
    'autoInstall': 'auto_install',
    'policyReason': 'policy_reason',
  },
);

Map<String, dynamic> _$IntegrationDiscoverResponseToJson(
  IntegrationDiscoverResponse instance,
) => <String, dynamic>{
  'domain': instance.domain,
  'routing_mode':
      _$IntegrationDiscoverResponseRoutingModeEnumEnumMap[instance
          .routingMode]!,
  'auto_install': instance.autoInstall,
  'policy_reason': ?instance.policyReason,
  'items': instance.items.map((e) => e.toJson()).toList(),
};

const _$IntegrationDiscoverResponseRoutingModeEnumEnumMap = {
  IntegrationDiscoverResponseRoutingModeEnum.digitalPreferred:
      'digital_preferred',
  IntegrationDiscoverResponseRoutingModeEnum.askOnDiscover: 'ask_on_discover',
  IntegrationDiscoverResponseRoutingModeEnum.forceBrowser: 'force_browser',
  IntegrationDiscoverResponseRoutingModeEnum.digitalOnly: 'digital_only',
};
