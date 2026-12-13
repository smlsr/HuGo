// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'account_model_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AccountModelPolicyCWProxy {
  AccountModelPolicy id(String id);

  AccountModelPolicy botId(String? botId);

  AccountModelPolicy roleName(String? roleName);

  AccountModelPolicy lockMode(ModelLockMode lockMode);

  AccountModelPolicy allowedModes(List<ModelRoutingMode> allowedModes);

  AccountModelPolicy lockedProfileId(String? lockedProfileId);

  AccountModelPolicy defaultCloudModel(String? defaultCloudModel);

  AccountModelPolicy allowedCloudModels(List<String>? allowedCloudModels);

  AccountModelPolicy allowedLocalProviders(List<String>? allowedLocalProviders);

  AccountModelPolicy allowLocalByok(bool allowLocalByok);

  AccountModelPolicy allowCustomProfileText(bool allowCustomProfileText);

  AccountModelPolicy maxReasoningEffort(
    ModelReasoningEffort maxReasoningEffort,
  );

  AccountModelPolicy maxCostTier(ModelCostTier maxCostTier);

  AccountModelPolicy updatedBy(String? updatedBy);

  AccountModelPolicy version(int version);

  AccountModelPolicy updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountModelPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountModelPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountModelPolicy call({
    String id,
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
    String? updatedBy,
    int version,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAccountModelPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAccountModelPolicy.copyWith.fieldName(...)`
class _$AccountModelPolicyCWProxyImpl implements _$AccountModelPolicyCWProxy {
  const _$AccountModelPolicyCWProxyImpl(this._value);

  final AccountModelPolicy _value;

  @override
  AccountModelPolicy id(String id) => this(id: id);

  @override
  AccountModelPolicy botId(String? botId) => this(botId: botId);

  @override
  AccountModelPolicy roleName(String? roleName) => this(roleName: roleName);

  @override
  AccountModelPolicy lockMode(ModelLockMode lockMode) =>
      this(lockMode: lockMode);

  @override
  AccountModelPolicy allowedModes(List<ModelRoutingMode> allowedModes) =>
      this(allowedModes: allowedModes);

  @override
  AccountModelPolicy lockedProfileId(String? lockedProfileId) =>
      this(lockedProfileId: lockedProfileId);

  @override
  AccountModelPolicy defaultCloudModel(String? defaultCloudModel) =>
      this(defaultCloudModel: defaultCloudModel);

  @override
  AccountModelPolicy allowedCloudModels(List<String>? allowedCloudModels) =>
      this(allowedCloudModels: allowedCloudModels);

  @override
  AccountModelPolicy allowedLocalProviders(
    List<String>? allowedLocalProviders,
  ) => this(allowedLocalProviders: allowedLocalProviders);

  @override
  AccountModelPolicy allowLocalByok(bool allowLocalByok) =>
      this(allowLocalByok: allowLocalByok);

  @override
  AccountModelPolicy allowCustomProfileText(bool allowCustomProfileText) =>
      this(allowCustomProfileText: allowCustomProfileText);

  @override
  AccountModelPolicy maxReasoningEffort(
    ModelReasoningEffort maxReasoningEffort,
  ) => this(maxReasoningEffort: maxReasoningEffort);

  @override
  AccountModelPolicy maxCostTier(ModelCostTier maxCostTier) =>
      this(maxCostTier: maxCostTier);

  @override
  AccountModelPolicy updatedBy(String? updatedBy) => this(updatedBy: updatedBy);

  @override
  AccountModelPolicy version(int version) => this(version: version);

  @override
  AccountModelPolicy updatedAt(DateTime updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AccountModelPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AccountModelPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  AccountModelPolicy call({
    Object? id = const $CopyWithPlaceholder(),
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
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return AccountModelPolicy(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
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
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $AccountModelPolicyCopyWith on AccountModelPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfAccountModelPolicy.copyWith(...)` or like so:`instanceOfAccountModelPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AccountModelPolicyCWProxy get copyWith =>
      _$AccountModelPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AccountModelPolicy _$AccountModelPolicyFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'AccountModelPolicy',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'lock_mode',
            'allowed_modes',
            'allow_local_byok',
            'allow_custom_profile_text',
            'max_reasoning_effort',
            'max_cost_tier',
            'version',
            'updated_at',
          ],
        );
        final val = AccountModelPolicy(
          id: $checkedConvert('id', (v) => v as String),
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
          updatedBy: $checkedConvert('updated_by', (v) => v as String?),
          version: $checkedConvert('version', (v) => (v as num).toInt()),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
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
        'updatedBy': 'updated_by',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$AccountModelPolicyToJson(AccountModelPolicy instance) =>
    <String, dynamic>{
      'id': instance.id,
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
      'updated_by': ?instance.updatedBy,
      'version': instance.version,
      'updated_at': instance.updatedAt.toIso8601String(),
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
