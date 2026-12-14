// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'update_jev_routing_profile_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpdateJevRoutingProfileRequestCWProxy {
  UpdateJevRoutingProfileRequest displayName(String? displayName);

  UpdateJevRoutingProfileRequest description(String? description);

  UpdateJevRoutingProfileRequest enabled(bool? enabled);

  UpdateJevRoutingProfileRequest costWeight(int? costWeight);

  UpdateJevRoutingProfileRequest qualityWeight(int? qualityWeight);

  UpdateJevRoutingProfileRequest latencyWeight(int? latencyWeight);

  UpdateJevRoutingProfileRequest simpleMaxChars(int? simpleMaxChars);

  UpdateJevRoutingProfileRequest complexMinChars(int? complexMinChars);

  UpdateJevRoutingProfileRequest maxCostTier(JevMaxCostTier? maxCostTier);

  UpdateJevRoutingProfileRequest candidateModels(List<String>? candidateModels);

  UpdateJevRoutingProfileRequest routingRules(JevRoutingRules? routingRules);

  UpdateJevRoutingProfileRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateJevRoutingProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateJevRoutingProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateJevRoutingProfileRequest call({
    String? displayName,
    String? description,
    bool? enabled,
    int? costWeight,
    int? qualityWeight,
    int? latencyWeight,
    int? simpleMaxChars,
    int? complexMinChars,
    JevMaxCostTier? maxCostTier,
    List<String>? candidateModels,
    JevRoutingRules? routingRules,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpdateJevRoutingProfileRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpdateJevRoutingProfileRequest.copyWith.fieldName(...)`
class _$UpdateJevRoutingProfileRequestCWProxyImpl
    implements _$UpdateJevRoutingProfileRequestCWProxy {
  const _$UpdateJevRoutingProfileRequestCWProxyImpl(this._value);

  final UpdateJevRoutingProfileRequest _value;

  @override
  UpdateJevRoutingProfileRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  UpdateJevRoutingProfileRequest description(String? description) =>
      this(description: description);

  @override
  UpdateJevRoutingProfileRequest enabled(bool? enabled) =>
      this(enabled: enabled);

  @override
  UpdateJevRoutingProfileRequest costWeight(int? costWeight) =>
      this(costWeight: costWeight);

  @override
  UpdateJevRoutingProfileRequest qualityWeight(int? qualityWeight) =>
      this(qualityWeight: qualityWeight);

  @override
  UpdateJevRoutingProfileRequest latencyWeight(int? latencyWeight) =>
      this(latencyWeight: latencyWeight);

  @override
  UpdateJevRoutingProfileRequest simpleMaxChars(int? simpleMaxChars) =>
      this(simpleMaxChars: simpleMaxChars);

  @override
  UpdateJevRoutingProfileRequest complexMinChars(int? complexMinChars) =>
      this(complexMinChars: complexMinChars);

  @override
  UpdateJevRoutingProfileRequest maxCostTier(JevMaxCostTier? maxCostTier) =>
      this(maxCostTier: maxCostTier);

  @override
  UpdateJevRoutingProfileRequest candidateModels(
    List<String>? candidateModels,
  ) => this(candidateModels: candidateModels);

  @override
  UpdateJevRoutingProfileRequest routingRules(JevRoutingRules? routingRules) =>
      this(routingRules: routingRules);

  @override
  UpdateJevRoutingProfileRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateJevRoutingProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateJevRoutingProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateJevRoutingProfileRequest call({
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? costWeight = const $CopyWithPlaceholder(),
    Object? qualityWeight = const $CopyWithPlaceholder(),
    Object? latencyWeight = const $CopyWithPlaceholder(),
    Object? simpleMaxChars = const $CopyWithPlaceholder(),
    Object? complexMinChars = const $CopyWithPlaceholder(),
    Object? maxCostTier = const $CopyWithPlaceholder(),
    Object? candidateModels = const $CopyWithPlaceholder(),
    Object? routingRules = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return UpdateJevRoutingProfileRequest(
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      costWeight: costWeight == const $CopyWithPlaceholder()
          ? _value.costWeight
          // ignore: cast_nullable_to_non_nullable
          : costWeight as int?,
      qualityWeight: qualityWeight == const $CopyWithPlaceholder()
          ? _value.qualityWeight
          // ignore: cast_nullable_to_non_nullable
          : qualityWeight as int?,
      latencyWeight: latencyWeight == const $CopyWithPlaceholder()
          ? _value.latencyWeight
          // ignore: cast_nullable_to_non_nullable
          : latencyWeight as int?,
      simpleMaxChars: simpleMaxChars == const $CopyWithPlaceholder()
          ? _value.simpleMaxChars
          // ignore: cast_nullable_to_non_nullable
          : simpleMaxChars as int?,
      complexMinChars: complexMinChars == const $CopyWithPlaceholder()
          ? _value.complexMinChars
          // ignore: cast_nullable_to_non_nullable
          : complexMinChars as int?,
      maxCostTier: maxCostTier == const $CopyWithPlaceholder()
          ? _value.maxCostTier
          // ignore: cast_nullable_to_non_nullable
          : maxCostTier as JevMaxCostTier?,
      candidateModels: candidateModels == const $CopyWithPlaceholder()
          ? _value.candidateModels
          // ignore: cast_nullable_to_non_nullable
          : candidateModels as List<String>?,
      routingRules: routingRules == const $CopyWithPlaceholder()
          ? _value.routingRules
          // ignore: cast_nullable_to_non_nullable
          : routingRules as JevRoutingRules?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $UpdateJevRoutingProfileRequestCopyWith
    on UpdateJevRoutingProfileRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpdateJevRoutingProfileRequest.copyWith(...)` or like so:`instanceOfUpdateJevRoutingProfileRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpdateJevRoutingProfileRequestCWProxy get copyWith =>
      _$UpdateJevRoutingProfileRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpdateJevRoutingProfileRequest _$UpdateJevRoutingProfileRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpdateJevRoutingProfileRequest',
  json,
  ($checkedConvert) {
    final val = UpdateJevRoutingProfileRequest(
      displayName: $checkedConvert('display_name', (v) => v as String?),
      description: $checkedConvert('description', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      costWeight: $checkedConvert('cost_weight', (v) => (v as num?)?.toInt()),
      qualityWeight: $checkedConvert(
        'quality_weight',
        (v) => (v as num?)?.toInt(),
      ),
      latencyWeight: $checkedConvert(
        'latency_weight',
        (v) => (v as num?)?.toInt(),
      ),
      simpleMaxChars: $checkedConvert(
        'simple_max_chars',
        (v) => (v as num?)?.toInt(),
      ),
      complexMinChars: $checkedConvert(
        'complex_min_chars',
        (v) => (v as num?)?.toInt(),
      ),
      maxCostTier: $checkedConvert(
        'max_cost_tier',
        (v) => $enumDecodeNullable(_$JevMaxCostTierEnumMap, v),
      ),
      candidateModels: $checkedConvert(
        'candidate_models',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      routingRules: $checkedConvert(
        'routing_rules',
        (v) => v == null
            ? null
            : JevRoutingRules.fromJson(v as Map<String, dynamic>),
      ),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'displayName': 'display_name',
    'costWeight': 'cost_weight',
    'qualityWeight': 'quality_weight',
    'latencyWeight': 'latency_weight',
    'simpleMaxChars': 'simple_max_chars',
    'complexMinChars': 'complex_min_chars',
    'maxCostTier': 'max_cost_tier',
    'candidateModels': 'candidate_models',
    'routingRules': 'routing_rules',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$UpdateJevRoutingProfileRequestToJson(
  UpdateJevRoutingProfileRequest instance,
) => <String, dynamic>{
  'display_name': ?instance.displayName,
  'description': ?instance.description,
  'enabled': ?instance.enabled,
  'cost_weight': ?instance.costWeight,
  'quality_weight': ?instance.qualityWeight,
  'latency_weight': ?instance.latencyWeight,
  'simple_max_chars': ?instance.simpleMaxChars,
  'complex_min_chars': ?instance.complexMinChars,
  'max_cost_tier': ?_$JevMaxCostTierEnumMap[instance.maxCostTier],
  'candidate_models': ?instance.candidateModels,
  'routing_rules': ?instance.routingRules?.toJson(),
  'expected_version': ?instance.expectedVersion,
};

const _$JevMaxCostTierEnumMap = {
  JevMaxCostTier.JevMaxCostTierEconomy: 'economy',
  JevMaxCostTier.JevMaxCostTierStandard: 'standard',
  JevMaxCostTier.JevMaxCostTierFlagship: 'flagship',
};
