// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'effective_model_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EffectiveModelPolicyCWProxy {
  EffectiveModelPolicy botId(String? botId);

  EffectiveModelPolicy roleName(String? roleName);

  EffectiveModelPolicy lockMode(ModelLockMode lockMode);

  EffectiveModelPolicy allowedModes(List<ModelRoutingMode> allowedModes);

  EffectiveModelPolicy lockedProfileId(String? lockedProfileId);

  EffectiveModelPolicy defaultCloudModel(String? defaultCloudModel);

  EffectiveModelPolicy allowedCloudModels(List<String>? allowedCloudModels);

  EffectiveModelPolicy allowedLocalProviders(
    List<String>? allowedLocalProviders,
  );

  EffectiveModelPolicy allowLocalByok(bool allowLocalByok);

  EffectiveModelPolicy allowCustomProfileText(bool allowCustomProfileText);

  EffectiveModelPolicy maxReasoningEffort(
    ModelReasoningEffort maxReasoningEffort,
  );

  EffectiveModelPolicy maxCostTier(ModelCostTier maxCostTier);

  EffectiveModelPolicy appliedPolicyIds(List<String> appliedPolicyIds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EffectiveModelPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EffectiveModelPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  EffectiveModelPolicy call({
    String? botId,
    String? roleName,
    ModelLockMode lockMode,
    List<ModelRoutingMode> allowedModes,
    String? lockedProfileId,
    String? defaultCloudModel,
    List<String>? allowedCloudModels,
    List<String>? allowedLocalProviders,
    bool allowLocalByok,
    bool allowCustomProfileText,
    ModelReasoningEffort maxReasoningEffort,
    ModelCostTier maxCostTier,
    List<String> appliedPolicyIds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEffectiveModelPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEffectiveModelPolicy.copyWith.fieldName(...)`
class _$EffectiveModelPolicyCWProxyImpl
    implements _$EffectiveModelPolicyCWProxy {
  const _$EffectiveModelPolicyCWProxyImpl(this._value);

  final EffectiveModelPolicy _value;

  @override
  EffectiveModelPolicy botId(String? botId) => this(botId: botId);

  @override
  EffectiveModelPolicy roleName(String? roleName) => this(roleName: roleName);

  @override
  EffectiveModelPolicy lockMode(ModelLockMode lockMode) =>
      this(lockMode: lockMode);

  @override
  EffectiveModelPolicy allowedModes(List<ModelRoutingMode> allowedModes) =>
      this(allowedModes: allowedModes);

  @override
  EffectiveModelPolicy lockedProfileId(String? lockedProfileId) =>
      this(lockedProfileId: lockedProfileId);

  @override
  EffectiveModelPolicy defaultCloudModel(String? defaultCloudModel) =>
      this(defaultCloudModel: defaultCloudModel);

  @override
  EffectiveModelPolicy allowedCloudModels(List<String>? allowedCloudModels) =>
      this(allowedCloudModels: allowedCloudModels);

  @override
  EffectiveModelPolicy allowedLocalProviders(
    List<String>? allowedLocalProviders,
  ) => this(allowedLocalProviders: allowedLocalProviders);

  @override
  EffectiveModelPolicy allowLocalByok(bool allowLocalByok) =>
      this(allowLocalByok: allowLocalByok);

  @override
  EffectiveModelPolicy allowCustomProfileText(bool allowCustomProfileText) =>
      this(allowCustomProfileText: allowCustomProfileText);

  @override
  EffectiveModelPolicy maxReasoningEffort(
    ModelReasoningEffort maxReasoningEffort,
  ) => this(maxReasoningEffort: maxReasoningEffort);

  @override
  EffectiveModelPolicy maxCostTier(ModelCostTier maxCostTier) =>
      this(maxCostTier: maxCostTier);

  @override
  EffectiveModelPolicy appliedPolicyIds(List<String> appliedPolicyIds) =>
      this(appliedPolicyIds: appliedPolicyIds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EffectiveModelPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EffectiveModelPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  EffectiveModelPolicy call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? roleName = const $CopyWithPlaceholder(),
    Object? lockMode = const $CopyWithPlaceholder(),
    Object? allowedModes = const $CopyWithPlaceholder(),
    Object? lockedProfileId = const $CopyWithPlaceholder(),
    Object? defaultCloudModel = const $CopyWithPlaceholder(),
    Object? allowedCloudModels = const $CopyWithPlaceholder(),
    Object? allowedLocalProviders = const $CopyWithPlaceholder(),
    Object? allowLocalByok = const $CopyWithPlaceholder(),
    Object? allowCustomProfileText = const $CopyWithPlaceholder(),
    Object? maxReasoningEffort = const $CopyWithPlaceholder(),
    Object? maxCostTier = const $CopyWithPlaceholder(),
    Object? appliedPolicyIds = const $CopyWithPlaceholder(),
  }) {
    return EffectiveModelPolicy(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      roleName: roleName == const $CopyWithPlaceholder()
          ? _value.roleName
          // ignore: cast_nullable_to_non_nullable
          : roleName as String?,
      lockMode: lockMode == const $CopyWithPlaceholder()
          ? _value.lockMode
          // ignore: cast_nullable_to_non_nullable
          : lockMode as ModelLockMode,
      allowedModes: allowedModes == const $CopyWithPlaceholder()
          ? _value.allowedModes
          // ignore: cast_nullable_to_non_nullable
          : allowedModes as List<ModelRoutingMode>,
      lockedProfileId: lockedProfileId == const $CopyWithPlaceholder()
          ? _value.lockedProfileId
          // ignore: cast_nullable_to_non_nullable
          : lockedProfileId as String?,
      defaultCloudModel: defaultCloudModel == const $CopyWithPlaceholder()
          ? _value.defaultCloudModel
          // ignore: cast_nullable_to_non_nullable
          : defaultCloudModel as String?,
      allowedCloudModels: allowedCloudModels == const $CopyWithPlaceholder()
          ? _value.allowedCloudModels
          // ignore: cast_nullable_to_non_nullable
          : allowedCloudModels as List<String>?,
      allowedLocalProviders:
          allowedLocalProviders == const $CopyWithPlaceholder()
          ? _value.allowedLocalProviders
          // ignore: cast_nullable_to_non_nullable
          : allowedLocalProviders as List<String>?,
      allowLocalByok: allowLocalByok == const $CopyWithPlaceholder()
          ? _value.allowLocalByok
          // ignore: cast_nullable_to_non_nullable
          : allowLocalByok as bool,
      allowCustomProfileText:
          allowCustomProfileText == const $CopyWithPlaceholder()
          ? _value.allowCustomProfileText
          // ignore: cast_nullable_to_non_nullable
          : allowCustomProfileText as bool,
      maxReasoningEffort: maxReasoningEffort == const $CopyWithPlaceholder()
          ? _value.maxReasoningEffort
          // ignore: cast_nullable_to_non_nullable
          : maxReasoningEffort as ModelReasoningEffort,
      maxCostTier: maxCostTier == const $CopyWithPlaceholder()
          ? _value.maxCostTier
          // ignore: cast_nullable_to_non_nullable
          : maxCostTier as ModelCostTier,
      appliedPolicyIds: appliedPolicyIds == const $CopyWithPlaceholder()
          ? _value.appliedPolicyIds
          // ignore: cast_nullable_to_non_nullable
          : appliedPolicyIds as List<String>,
    );
  }
}

extension $EffectiveModelPolicyCopyWith on EffectiveModelPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfEffectiveModelPolicy.copyWith(...)` or like so:`instanceOfEffectiveModelPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EffectiveModelPolicyCWProxy get copyWith =>
      _$EffectiveModelPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EffectiveModelPolicy _$EffectiveModelPolicyFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EffectiveModelPolicy',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'lock_mode',
        'allowed_modes',
        'allow_local_byok',
        'allow_custom_profile_text',
        'max_reasoning_effort',
        'max_cost_tier',
        'applied_policy_ids',
      ],
    );
    final val = EffectiveModelPolicy(
      botId: $checkedConvert('bot_id', (v) => v as String?),
      roleName: $checkedConvert('role_name', (v) => v as String?),
      lockMode: $checkedConvert(
        'lock_mode',
        (v) => $enumDecode(_$ModelLockModeEnumMap, v),
      ),
      allowedModes: $checkedConvert(
        'allowed_modes',
        (v) => (v as List<dynamic>)
            .map((e) => $enumDecode(_$ModelRoutingModeEnumMap, e))
            .toList(),
      ),
      lockedProfileId: $checkedConvert(
        'locked_profile_id',
        (v) => v as String?,
      ),
      defaultCloudModel: $checkedConvert(
        'default_cloud_model',
        (v) => v as String?,
      ),
      allowedCloudModels: $checkedConvert(
        'allowed_cloud_models',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      allowedLocalProviders: $checkedConvert(
        'allowed_local_providers',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      allowLocalByok: $checkedConvert('allow_local_byok', (v) => v as bool),
      allowCustomProfileText: $checkedConvert(
        'allow_custom_profile_text',
        (v) => v as bool,
      ),
      maxReasoningEffort: $checkedConvert(
        'max_reasoning_effort',
        (v) => $enumDecode(_$ModelReasoningEffortEnumMap, v),
      ),
      maxCostTier: $checkedConvert(
        'max_cost_tier',
        (v) => $enumDecode(_$ModelCostTierEnumMap, v),
      ),
      appliedPolicyIds: $checkedConvert(
        'applied_policy_ids',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'roleName': 'role_name',
    'lockMode': 'lock_mode',
    'allowedModes': 'allowed_modes',
    'lockedProfileId': 'locked_profile_id',
    'defaultCloudModel': 'default_cloud_model',
    'allowedCloudModels': 'allowed_cloud_models',
    'allowedLocalProviders': 'allowed_local_providers',
    'allowLocalByok': 'allow_local_byok',
    'allowCustomProfileText': 'allow_custom_profile_text',
    'maxReasoningEffort': 'max_reasoning_effort',
    'maxCostTier': 'max_cost_tier',
    'appliedPolicyIds': 'applied_policy_ids',
  },
);

Map<String, dynamic> _$EffectiveModelPolicyToJson(
  EffectiveModelPolicy instance,
) => <String, dynamic>{
  'bot_id': ?instance.botId,
  'role_name': ?instance.roleName,
  'lock_mode': _$ModelLockModeEnumMap[instance.lockMode]!,
  'allowed_modes': instance.allowedModes
      .map((e) => _$ModelRoutingModeEnumMap[e]!)
      .toList(),
  'locked_profile_id': ?instance.lockedProfileId,
  'default_cloud_model': ?instance.defaultCloudModel,
  'allowed_cloud_models': ?instance.allowedCloudModels,
  'allowed_local_providers': ?instance.allowedLocalProviders,
  'allow_local_byok': instance.allowLocalByok,
  'allow_custom_profile_text': instance.allowCustomProfileText,
  'max_reasoning_effort':
      _$ModelReasoningEffortEnumMap[instance.maxReasoningEffort]!,
  'max_cost_tier': _$ModelCostTierEnumMap[instance.maxCostTier]!,
  'applied_policy_ids': instance.appliedPolicyIds,
};

const _$ModelLockModeEnumMap = {
  ModelLockMode.unrestricted: 'unrestricted',
  ModelLockMode.curated: 'curated',
  ModelLockMode.profileLocked: 'profile_locked',
  ModelLockMode.cloudAutoOnly: 'cloud_auto_only',
};

const _$ModelRoutingModeEnumMap = {
  ModelRoutingMode.cloud: 'cloud',
  ModelRoutingMode.profile: 'profile',
  ModelRoutingMode.manual: 'manual',
};

const _$ModelReasoningEffortEnumMap = {
  ModelReasoningEffort.auto: 'auto',
  ModelReasoningEffort.none: 'none',
  ModelReasoningEffort.low: 'low',
  ModelReasoningEffort.medium: 'medium',
  ModelReasoningEffort.high: 'high',
  ModelReasoningEffort.max: 'max',
};

const _$ModelCostTierEnumMap = {
  ModelCostTier.economy: 'economy',
  ModelCostTier.standard: 'standard',
  ModelCostTier.flagship: 'flagship',
  ModelCostTier.unlimited: 'unlimited',
};
