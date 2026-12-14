// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_overview.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostOverviewCWProxy {
  PlatformBifrostOverview serviceName(String serviceName);

  PlatformBifrostOverview routingPlane(InferenceRoutingPlane routingPlane);

  PlatformBifrostOverview boundaryPolicy(String boundaryPolicy);

  PlatformBifrostOverview routerHealth(String routerHealth);

  PlatformBifrostOverview googleBackendMode(String googleBackendMode);

  PlatformBifrostOverview activeProviderPools(List<String> activeProviderPools);

  PlatformBifrostOverview upstreamProviders(
    List<PlatformBifrostProvider> upstreamProviders,
  );

  PlatformBifrostOverview offeredModels(List<InferenceModel> offeredModels);

  PlatformBifrostOverview enabledModels(List<String>? enabledModels);

  PlatformBifrostOverview metering(PlatformInferenceMeteringSummary metering);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostOverview(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostOverview(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostOverview call({
    String serviceName,
    InferenceRoutingPlane routingPlane,
    String boundaryPolicy,
    String routerHealth,
    String googleBackendMode,
    List<String> activeProviderPools,
    List<PlatformBifrostProvider> upstreamProviders,
    List<InferenceModel> offeredModels,
    List<String>? enabledModels,
    PlatformInferenceMeteringSummary metering,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostOverview.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostOverview.copyWith.fieldName(...)`
class _$PlatformBifrostOverviewCWProxyImpl
    implements _$PlatformBifrostOverviewCWProxy {
  const _$PlatformBifrostOverviewCWProxyImpl(this._value);

  final PlatformBifrostOverview _value;

  @override
  PlatformBifrostOverview serviceName(String serviceName) =>
      this(serviceName: serviceName);

  @override
  PlatformBifrostOverview routingPlane(InferenceRoutingPlane routingPlane) =>
      this(routingPlane: routingPlane);

  @override
  PlatformBifrostOverview boundaryPolicy(String boundaryPolicy) =>
      this(boundaryPolicy: boundaryPolicy);

  @override
  PlatformBifrostOverview routerHealth(String routerHealth) =>
      this(routerHealth: routerHealth);

  @override
  PlatformBifrostOverview googleBackendMode(String googleBackendMode) =>
      this(googleBackendMode: googleBackendMode);

  @override
  PlatformBifrostOverview activeProviderPools(
    List<String> activeProviderPools,
  ) => this(activeProviderPools: activeProviderPools);

  @override
  PlatformBifrostOverview upstreamProviders(
    List<PlatformBifrostProvider> upstreamProviders,
  ) => this(upstreamProviders: upstreamProviders);

  @override
  PlatformBifrostOverview offeredModels(List<InferenceModel> offeredModels) =>
      this(offeredModels: offeredModels);

  @override
  PlatformBifrostOverview enabledModels(List<String>? enabledModels) =>
      this(enabledModels: enabledModels);

  @override
  PlatformBifrostOverview metering(PlatformInferenceMeteringSummary metering) =>
      this(metering: metering);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostOverview(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostOverview(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostOverview call({
    Object? serviceName = const $CopyWithPlaceholder(),
    Object? routingPlane = const $CopyWithPlaceholder(),
    Object? boundaryPolicy = const $CopyWithPlaceholder(),
    Object? routerHealth = const $CopyWithPlaceholder(),
    Object? googleBackendMode = const $CopyWithPlaceholder(),
    Object? activeProviderPools = const $CopyWithPlaceholder(),
    Object? upstreamProviders = const $CopyWithPlaceholder(),
    Object? offeredModels = const $CopyWithPlaceholder(),
    Object? enabledModels = const $CopyWithPlaceholder(),
    Object? metering = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostOverview(
      serviceName: serviceName == const $CopyWithPlaceholder()
          ? _value.serviceName
          // ignore: cast_nullable_to_non_nullable
          : serviceName as String,
      routingPlane: routingPlane == const $CopyWithPlaceholder()
          ? _value.routingPlane
          // ignore: cast_nullable_to_non_nullable
          : routingPlane as InferenceRoutingPlane,
      boundaryPolicy: boundaryPolicy == const $CopyWithPlaceholder()
          ? _value.boundaryPolicy
          // ignore: cast_nullable_to_non_nullable
          : boundaryPolicy as String,
      routerHealth: routerHealth == const $CopyWithPlaceholder()
          ? _value.routerHealth
          // ignore: cast_nullable_to_non_nullable
          : routerHealth as String,
      googleBackendMode: googleBackendMode == const $CopyWithPlaceholder()
          ? _value.googleBackendMode
          // ignore: cast_nullable_to_non_nullable
          : googleBackendMode as String,
      activeProviderPools: activeProviderPools == const $CopyWithPlaceholder()
          ? _value.activeProviderPools
          // ignore: cast_nullable_to_non_nullable
          : activeProviderPools as List<String>,
      upstreamProviders: upstreamProviders == const $CopyWithPlaceholder()
          ? _value.upstreamProviders
          // ignore: cast_nullable_to_non_nullable
          : upstreamProviders as List<PlatformBifrostProvider>,
      offeredModels: offeredModels == const $CopyWithPlaceholder()
          ? _value.offeredModels
          // ignore: cast_nullable_to_non_nullable
          : offeredModels as List<InferenceModel>,
      enabledModels: enabledModels == const $CopyWithPlaceholder()
          ? _value.enabledModels
          // ignore: cast_nullable_to_non_nullable
          : enabledModels as List<String>?,
      metering: metering == const $CopyWithPlaceholder()
          ? _value.metering
          // ignore: cast_nullable_to_non_nullable
          : metering as PlatformInferenceMeteringSummary,
    );
  }
}

extension $PlatformBifrostOverviewCopyWith on PlatformBifrostOverview {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostOverview.copyWith(...)` or like so:`instanceOfPlatformBifrostOverview.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostOverviewCWProxy get copyWith =>
      _$PlatformBifrostOverviewCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostOverview _$PlatformBifrostOverviewFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostOverview',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'service_name',
        'routing_plane',
        'boundary_policy',
        'router_health',
        'google_backend_mode',
        'active_provider_pools',
        'upstream_providers',
        'offered_models',
        'metering',
      ],
    );
    final val = PlatformBifrostOverview(
      serviceName: $checkedConvert('service_name', (v) => v as String),
      routingPlane: $checkedConvert(
        'routing_plane',
        (v) => $enumDecode(_$InferenceRoutingPlaneEnumMap, v),
      ),
      boundaryPolicy: $checkedConvert('boundary_policy', (v) => v as String),
      routerHealth: $checkedConvert('router_health', (v) => v as String),
      googleBackendMode: $checkedConvert(
        'google_backend_mode',
        (v) => v as String,
      ),
      activeProviderPools: $checkedConvert(
        'active_provider_pools',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      upstreamProviders: $checkedConvert(
        'upstream_providers',
        (v) => (v as List<dynamic>)
            .map(
              (e) =>
                  PlatformBifrostProvider.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      offeredModels: $checkedConvert(
        'offered_models',
        (v) => (v as List<dynamic>)
            .map((e) => InferenceModel.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      enabledModels: $checkedConvert(
        'enabled_models',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      metering: $checkedConvert(
        'metering',
        (v) => PlatformInferenceMeteringSummary.fromJson(
          v as Map<String, dynamic>,
        ),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'serviceName': 'service_name',
    'routingPlane': 'routing_plane',
    'boundaryPolicy': 'boundary_policy',
    'routerHealth': 'router_health',
    'googleBackendMode': 'google_backend_mode',
    'activeProviderPools': 'active_provider_pools',
    'upstreamProviders': 'upstream_providers',
    'offeredModels': 'offered_models',
    'enabledModels': 'enabled_models',
  },
);

Map<String, dynamic> _$PlatformBifrostOverviewToJson(
  PlatformBifrostOverview instance,
) => <String, dynamic>{
  'service_name': instance.serviceName,
  'routing_plane': _$InferenceRoutingPlaneEnumMap[instance.routingPlane]!,
  'boundary_policy': instance.boundaryPolicy,
  'router_health': instance.routerHealth,
  'google_backend_mode': instance.googleBackendMode,
  'active_provider_pools': instance.activeProviderPools,
  'upstream_providers': instance.upstreamProviders
      .map((e) => e.toJson())
      .toList(),
  'offered_models': instance.offeredModels.map((e) => e.toJson()).toList(),
  'enabled_models': ?instance.enabledModels,
  'metering': instance.metering.toJson(),
};

const _$InferenceRoutingPlaneEnumMap = {
  InferenceRoutingPlane.cloudBifrost: 'cloud_bifrost',
  InferenceRoutingPlane.directProvider: 'direct_provider',
};
