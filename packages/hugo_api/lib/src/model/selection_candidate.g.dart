// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'selection_candidate.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SelectionCandidateCWProxy {
  SelectionCandidate modelRef(String modelRef);

  SelectionCandidate providerScope(ModelProviderScope providerScope);

  SelectionCandidate provider(String provider);

  SelectionCandidate modelId(String modelId);

  SelectionCandidate displayName(String? displayName);

  SelectionCandidate aliases(List<String>? aliases);

  SelectionCandidate costTier(ModelCostTier costTier);

  SelectionCandidate supportsReasoningEffort(bool? supportsReasoningEffort);

  SelectionCandidate supportsTools(bool? supportsTools);

  SelectionCandidate supportsVision(bool? supportsVision);

  SelectionCandidate contextWindow(int? contextWindow);

  SelectionCandidate routerEligible(bool? routerEligible);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectionCandidate(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectionCandidate(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectionCandidate call({
    String modelRef,
    ModelProviderScope providerScope,
    String provider,
    String modelId,
    String? displayName,
    List<String>? aliases,
    ModelCostTier costTier,
    bool? supportsReasoningEffort,
    bool? supportsTools,
    bool? supportsVision,
    int? contextWindow,
    bool? routerEligible,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSelectionCandidate.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSelectionCandidate.copyWith.fieldName(...)`
class _$SelectionCandidateCWProxyImpl implements _$SelectionCandidateCWProxy {
  const _$SelectionCandidateCWProxyImpl(this._value);

  final SelectionCandidate _value;

  @override
  SelectionCandidate modelRef(String modelRef) => this(modelRef: modelRef);

  @override
  SelectionCandidate providerScope(ModelProviderScope providerScope) =>
      this(providerScope: providerScope);

  @override
  SelectionCandidate provider(String provider) => this(provider: provider);

  @override
  SelectionCandidate modelId(String modelId) => this(modelId: modelId);

  @override
  SelectionCandidate displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  SelectionCandidate aliases(List<String>? aliases) => this(aliases: aliases);

  @override
  SelectionCandidate costTier(ModelCostTier costTier) =>
      this(costTier: costTier);

  @override
  SelectionCandidate supportsReasoningEffort(bool? supportsReasoningEffort) =>
      this(supportsReasoningEffort: supportsReasoningEffort);

  @override
  SelectionCandidate supportsTools(bool? supportsTools) =>
      this(supportsTools: supportsTools);

  @override
  SelectionCandidate supportsVision(bool? supportsVision) =>
      this(supportsVision: supportsVision);

  @override
  SelectionCandidate contextWindow(int? contextWindow) =>
      this(contextWindow: contextWindow);

  @override
  SelectionCandidate routerEligible(bool? routerEligible) =>
      this(routerEligible: routerEligible);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SelectionCandidate(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SelectionCandidate(...).copyWith(id: 12, name: "My name")
  /// ````
  SelectionCandidate call({
    Object? modelRef = const $CopyWithPlaceholder(),
    Object? providerScope = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? modelId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? aliases = const $CopyWithPlaceholder(),
    Object? costTier = const $CopyWithPlaceholder(),
    Object? supportsReasoningEffort = const $CopyWithPlaceholder(),
    Object? supportsTools = const $CopyWithPlaceholder(),
    Object? supportsVision = const $CopyWithPlaceholder(),
    Object? contextWindow = const $CopyWithPlaceholder(),
    Object? routerEligible = const $CopyWithPlaceholder(),
  }) {
    return SelectionCandidate(
      modelRef: modelRef == const $CopyWithPlaceholder()
          ? _value.modelRef
          // ignore: cast_nullable_to_non_nullable
          : modelRef as String,
      providerScope: providerScope == const $CopyWithPlaceholder()
          ? _value.providerScope
          // ignore: cast_nullable_to_non_nullable
          : providerScope as ModelProviderScope,
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as String,
      modelId: modelId == const $CopyWithPlaceholder()
          ? _value.modelId
          // ignore: cast_nullable_to_non_nullable
          : modelId as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      aliases: aliases == const $CopyWithPlaceholder()
          ? _value.aliases
          // ignore: cast_nullable_to_non_nullable
          : aliases as List<String>?,
      costTier: costTier == const $CopyWithPlaceholder()
          ? _value.costTier
          // ignore: cast_nullable_to_non_nullable
          : costTier as ModelCostTier,
      supportsReasoningEffort:
          supportsReasoningEffort == const $CopyWithPlaceholder()
          ? _value.supportsReasoningEffort
          // ignore: cast_nullable_to_non_nullable
          : supportsReasoningEffort as bool?,
      supportsTools: supportsTools == const $CopyWithPlaceholder()
          ? _value.supportsTools
          // ignore: cast_nullable_to_non_nullable
          : supportsTools as bool?,
      supportsVision: supportsVision == const $CopyWithPlaceholder()
          ? _value.supportsVision
          // ignore: cast_nullable_to_non_nullable
          : supportsVision as bool?,
      contextWindow: contextWindow == const $CopyWithPlaceholder()
          ? _value.contextWindow
          // ignore: cast_nullable_to_non_nullable
          : contextWindow as int?,
      routerEligible: routerEligible == const $CopyWithPlaceholder()
          ? _value.routerEligible
          // ignore: cast_nullable_to_non_nullable
          : routerEligible as bool?,
    );
  }
}

extension $SelectionCandidateCopyWith on SelectionCandidate {
  /// Returns a callable class that can be used as follows: `instanceOfSelectionCandidate.copyWith(...)` or like so:`instanceOfSelectionCandidate.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SelectionCandidateCWProxy get copyWith =>
      _$SelectionCandidateCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SelectionCandidate _$SelectionCandidateFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SelectionCandidate',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'model_ref',
            'provider_scope',
            'provider',
            'model_id',
            'cost_tier',
          ],
        );
        final val = SelectionCandidate(
          modelRef: $checkedConvert('model_ref', (v) => v as String),
          providerScope: $checkedConvert(
            'provider_scope',
            (v) => $enumDecode(_$ModelProviderScopeEnumMap, v),
          ),
          provider: $checkedConvert('provider', (v) => v as String),
          modelId: $checkedConvert('model_id', (v) => v as String),
          displayName: $checkedConvert('display_name', (v) => v as String?),
          aliases: $checkedConvert(
            'aliases',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          costTier: $checkedConvert(
            'cost_tier',
            (v) => $enumDecode(_$ModelCostTierEnumMap, v),
          ),
          supportsReasoningEffort: $checkedConvert(
            'supports_reasoning_effort',
            (v) => v as bool?,
          ),
          supportsTools: $checkedConvert('supports_tools', (v) => v as bool?),
          supportsVision: $checkedConvert('supports_vision', (v) => v as bool?),
          contextWindow: $checkedConvert(
            'context_window',
            (v) => (v as num?)?.toInt(),
          ),
          routerEligible: $checkedConvert('router_eligible', (v) => v as bool?),
        );
        return val;
      },
      fieldKeyMap: const {
        'modelRef': 'model_ref',
        'providerScope': 'provider_scope',
        'modelId': 'model_id',
        'displayName': 'display_name',
        'costTier': 'cost_tier',
        'supportsReasoningEffort': 'supports_reasoning_effort',
        'supportsTools': 'supports_tools',
        'supportsVision': 'supports_vision',
        'contextWindow': 'context_window',
        'routerEligible': 'router_eligible',
      },
    );

Map<String, dynamic> _$SelectionCandidateToJson(SelectionCandidate instance) =>
    <String, dynamic>{
      'model_ref': instance.modelRef,
      'provider_scope': _$ModelProviderScopeEnumMap[instance.providerScope]!,
      'provider': instance.provider,
      'model_id': instance.modelId,
      'display_name': ?instance.displayName,
      'aliases': ?instance.aliases,
      'cost_tier': _$ModelCostTierEnumMap[instance.costTier]!,
      'supports_reasoning_effort': ?instance.supportsReasoningEffort,
      'supports_tools': ?instance.supportsTools,
      'supports_vision': ?instance.supportsVision,
      'context_window': ?instance.contextWindow,
      'router_eligible': ?instance.routerEligible,
    };

const _$ModelProviderScopeEnumMap = {
  ModelProviderScope.cloud: 'cloud',
  ModelProviderScope.local: 'local',
};

const _$ModelCostTierEnumMap = {
  ModelCostTier.economy: 'economy',
  ModelCostTier.standard: 'standard',
  ModelCostTier.flagship: 'flagship',
  ModelCostTier.unlimited: 'unlimited',
};
