// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_model.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostModelCWProxy {
  PlatformBifrostModel modelId(String modelId);

  PlatformBifrostModel displayName(String displayName);

  PlatformBifrostModel provider(String provider);

  PlatformBifrostModel providerDisplayName(String providerDisplayName);

  PlatformBifrostModel upstreamModel(String? upstreamModel);

  PlatformBifrostModel contextWindow(int? contextWindow);

  PlatformBifrostModel supportsTools(bool? supportsTools);

  PlatformBifrostModel supportsVision(bool? supportsVision);

  PlatformBifrostModel enabledInRouter(bool enabledInRouter);

  PlatformBifrostModel catalogEnabled(bool catalogEnabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostModel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostModel(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostModel call({
    String modelId,
    String displayName,
    String provider,
    String providerDisplayName,
    String? upstreamModel,
    int? contextWindow,
    bool? supportsTools,
    bool? supportsVision,
    bool enabledInRouter,
    bool catalogEnabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostModel.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostModel.copyWith.fieldName(...)`
class _$PlatformBifrostModelCWProxyImpl
    implements _$PlatformBifrostModelCWProxy {
  const _$PlatformBifrostModelCWProxyImpl(this._value);

  final PlatformBifrostModel _value;

  @override
  PlatformBifrostModel modelId(String modelId) => this(modelId: modelId);

  @override
  PlatformBifrostModel displayName(String displayName) =>
      this(displayName: displayName);

  @override
  PlatformBifrostModel provider(String provider) => this(provider: provider);

  @override
  PlatformBifrostModel providerDisplayName(String providerDisplayName) =>
      this(providerDisplayName: providerDisplayName);

  @override
  PlatformBifrostModel upstreamModel(String? upstreamModel) =>
      this(upstreamModel: upstreamModel);

  @override
  PlatformBifrostModel contextWindow(int? contextWindow) =>
      this(contextWindow: contextWindow);

  @override
  PlatformBifrostModel supportsTools(bool? supportsTools) =>
      this(supportsTools: supportsTools);

  @override
  PlatformBifrostModel supportsVision(bool? supportsVision) =>
      this(supportsVision: supportsVision);

  @override
  PlatformBifrostModel enabledInRouter(bool enabledInRouter) =>
      this(enabledInRouter: enabledInRouter);

  @override
  PlatformBifrostModel catalogEnabled(bool catalogEnabled) =>
      this(catalogEnabled: catalogEnabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostModel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostModel(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostModel call({
    Object? modelId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? providerDisplayName = const $CopyWithPlaceholder(),
    Object? upstreamModel = const $CopyWithPlaceholder(),
    Object? contextWindow = const $CopyWithPlaceholder(),
    Object? supportsTools = const $CopyWithPlaceholder(),
    Object? supportsVision = const $CopyWithPlaceholder(),
    Object? enabledInRouter = const $CopyWithPlaceholder(),
    Object? catalogEnabled = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostModel(
      modelId: modelId == const $CopyWithPlaceholder()
          ? _value.modelId
          // ignore: cast_nullable_to_non_nullable
          : modelId as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      provider: provider == const $CopyWithPlaceholder()
          ? _value.provider
          // ignore: cast_nullable_to_non_nullable
          : provider as String,
      providerDisplayName: providerDisplayName == const $CopyWithPlaceholder()
          ? _value.providerDisplayName
          // ignore: cast_nullable_to_non_nullable
          : providerDisplayName as String,
      upstreamModel: upstreamModel == const $CopyWithPlaceholder()
          ? _value.upstreamModel
          // ignore: cast_nullable_to_non_nullable
          : upstreamModel as String?,
      contextWindow: contextWindow == const $CopyWithPlaceholder()
          ? _value.contextWindow
          // ignore: cast_nullable_to_non_nullable
          : contextWindow as int?,
      supportsTools: supportsTools == const $CopyWithPlaceholder()
          ? _value.supportsTools
          // ignore: cast_nullable_to_non_nullable
          : supportsTools as bool?,
      supportsVision: supportsVision == const $CopyWithPlaceholder()
          ? _value.supportsVision
          // ignore: cast_nullable_to_non_nullable
          : supportsVision as bool?,
      enabledInRouter: enabledInRouter == const $CopyWithPlaceholder()
          ? _value.enabledInRouter
          // ignore: cast_nullable_to_non_nullable
          : enabledInRouter as bool,
      catalogEnabled: catalogEnabled == const $CopyWithPlaceholder()
          ? _value.catalogEnabled
          // ignore: cast_nullable_to_non_nullable
          : catalogEnabled as bool,
    );
  }
}

extension $PlatformBifrostModelCopyWith on PlatformBifrostModel {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostModel.copyWith(...)` or like so:`instanceOfPlatformBifrostModel.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostModelCWProxy get copyWith =>
      _$PlatformBifrostModelCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostModel _$PlatformBifrostModelFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostModel',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'model_id',
        'display_name',
        'provider',
        'provider_display_name',
        'enabled_in_router',
        'catalog_enabled',
      ],
    );
    final val = PlatformBifrostModel(
      modelId: $checkedConvert('model_id', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      provider: $checkedConvert('provider', (v) => v as String),
      providerDisplayName: $checkedConvert(
        'provider_display_name',
        (v) => v as String,
      ),
      upstreamModel: $checkedConvert('upstream_model', (v) => v as String?),
      contextWindow: $checkedConvert(
        'context_window',
        (v) => (v as num?)?.toInt(),
      ),
      supportsTools: $checkedConvert('supports_tools', (v) => v as bool?),
      supportsVision: $checkedConvert('supports_vision', (v) => v as bool?),
      enabledInRouter: $checkedConvert('enabled_in_router', (v) => v as bool),
      catalogEnabled: $checkedConvert('catalog_enabled', (v) => v as bool),
    );
    return val;
  },
  fieldKeyMap: const {
    'modelId': 'model_id',
    'displayName': 'display_name',
    'providerDisplayName': 'provider_display_name',
    'upstreamModel': 'upstream_model',
    'contextWindow': 'context_window',
    'supportsTools': 'supports_tools',
    'supportsVision': 'supports_vision',
    'enabledInRouter': 'enabled_in_router',
    'catalogEnabled': 'catalog_enabled',
  },
);

Map<String, dynamic> _$PlatformBifrostModelToJson(
  PlatformBifrostModel instance,
) => <String, dynamic>{
  'model_id': instance.modelId,
  'display_name': instance.displayName,
  'provider': instance.provider,
  'provider_display_name': instance.providerDisplayName,
  'upstream_model': ?instance.upstreamModel,
  'context_window': ?instance.contextWindow,
  'supports_tools': ?instance.supportsTools,
  'supports_vision': ?instance.supportsVision,
  'enabled_in_router': instance.enabledInRouter,
  'catalog_enabled': instance.catalogEnabled,
};
