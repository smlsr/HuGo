// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_jev_routing_profile_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateJevRoutingProfileRequestCWProxy {
  CreateJevRoutingProfileRequest slug(String slug);

  CreateJevRoutingProfileRequest displayName(String displayName);

  CreateJevRoutingProfileRequest description(String? description);

  CreateJevRoutingProfileRequest enabled(bool? enabled);

  CreateJevRoutingProfileRequest costWeight(int? costWeight);

  CreateJevRoutingProfileRequest qualityWeight(int? qualityWeight);

  CreateJevRoutingProfileRequest latencyWeight(int? latencyWeight);

  CreateJevRoutingProfileRequest simpleMaxChars(int? simpleMaxChars);

  CreateJevRoutingProfileRequest complexMinChars(int? complexMinChars);

  CreateJevRoutingProfileRequest maxCostTier(JevMaxCostTier? maxCostTier);

  CreateJevRoutingProfileRequest candidateModels(List<String>? candidateModels);

  CreateJevRoutingProfileRequest routingRules(JevRoutingRules? routingRules);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateJevRoutingProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateJevRoutingProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateJevRoutingProfileRequest call({
    String slug,
    String displayName,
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
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateJevRoutingProfileRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateJevRoutingProfileRequest.copyWith.fieldName(...)`
class _$CreateJevRoutingProfileRequestCWProxyImpl
    implements _$CreateJevRoutingProfileRequestCWProxy {
  const _$CreateJevRoutingProfileRequestCWProxyImpl(this._value);

  final CreateJevRoutingProfileRequest _value;

  @override
  CreateJevRoutingProfileRequest slug(String slug) => this(slug: slug);

  @override
  CreateJevRoutingProfileRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  CreateJevRoutingProfileRequest description(String? description) =>
      this(description: description);

  @override
  CreateJevRoutingProfileRequest enabled(bool? enabled) =>
      this(enabled: enabled);

  @override
  CreateJevRoutingProfileRequest costWeight(int? costWeight) =>
      this(costWeight: costWeight);

  @override
  CreateJevRoutingProfileRequest qualityWeight(int? qualityWeight) =>
      this(qualityWeight: qualityWeight);

  @override
  CreateJevRoutingProfileRequest latencyWeight(int? latencyWeight) =>
      this(latencyWeight: latencyWeight);

  @override
  CreateJevRoutingProfileRequest simpleMaxChars(int? simpleMaxChars) =>
      this(simpleMaxChars: simpleMaxChars);

  @override
  CreateJevRoutingProfileRequest complexMinChars(int? complexMinChars) =>
      this(complexMinChars: complexMinChars);

  @override
  CreateJevRoutingProfileRequest maxCostTier(JevMaxCostTier? maxCostTier) =>
      this(maxCostTier: maxCostTier);

  @override
  CreateJevRoutingProfileRequest candidateModels(
    List<String>? candidateModels,
  ) => this(candidateModels: candidateModels);

  @override
  CreateJevRoutingProfileRequest routingRules(JevRoutingRules? routingRules) =>
      this(routingRules: routingRules);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateJevRoutingProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateJevRoutingProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateJevRoutingProfileRequest call({
    Object? slug = const $CopyWithPlaceholder(),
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
  }) {
    return CreateJevRoutingProfileRequest(
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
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
    );
  }
}

extension $CreateJevRoutingProfileRequestCopyWith
    on CreateJevRoutingProfileRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateJevRoutingProfileRequest.copyWith(...)` or like so:`instanceOfCreateJevRoutingProfileRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateJevRoutingProfileRequestCWProxy get copyWith =>
      _$CreateJevRoutingProfileRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateJevRoutingProfileRequest _$CreateJevRoutingProfileRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateJevRoutingProfileRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['slug', 'display_name']);
    final val = CreateJevRoutingProfileRequest(
      slug: $checkedConvert('slug', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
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
  },
);

Map<String, dynamic> _$CreateJevRoutingProfileRequestToJson(
  CreateJevRoutingProfileRequest instance,
) => <String, dynamic>{
  'slug': instance.slug,
  'display_name': instance.displayName,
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
};

const _$JevMaxCostTierEnumMap = {
  JevMaxCostTier.JevMaxCostTierEconomy: 'economy',
  JevMaxCostTier.JevMaxCostTierStandard: 'standard',
  JevMaxCostTier.JevMaxCostTierFlagship: 'flagship',
};
