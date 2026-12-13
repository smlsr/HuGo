// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_inference_catalog_model.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamInferenceCatalogModelCWProxy {
  TeamInferenceCatalogModel modelRef(String modelRef);

  TeamInferenceCatalogModel displayName(String displayName);

  TeamInferenceCatalogModel provider(String provider);

  TeamInferenceCatalogModel providerDisplayName(String providerDisplayName);

  TeamInferenceCatalogModel source_(
    TeamInferenceCatalogModelSource_Enum source_,
  );

  TeamInferenceCatalogModel routingPlane(InferenceRoutingPlane routingPlane);

  TeamInferenceCatalogModel enabled(bool enabled);

  TeamInferenceCatalogModel keyId(String? keyId);

  TeamInferenceCatalogModel keyLabel(String? keyLabel);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamInferenceCatalogModel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamInferenceCatalogModel(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamInferenceCatalogModel call({
    String modelRef,
    String displayName,
    String provider,
    String providerDisplayName,
    TeamInferenceCatalogModelSource_Enum source_,
    InferenceRoutingPlane routingPlane,
    bool enabled,
    String? keyId,
    String? keyLabel,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamInferenceCatalogModel.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamInferenceCatalogModel.copyWith.fieldName(...)`
class _$TeamInferenceCatalogModelCWProxyImpl
    implements _$TeamInferenceCatalogModelCWProxy {
  const _$TeamInferenceCatalogModelCWProxyImpl(this._value);

  final TeamInferenceCatalogModel _value;

  @override
  TeamInferenceCatalogModel modelRef(String modelRef) =>
      this(modelRef: modelRef);

  @override
  TeamInferenceCatalogModel displayName(String displayName) =>
      this(displayName: displayName);

  @override
  TeamInferenceCatalogModel provider(String provider) =>
      this(provider: provider);

  @override
  TeamInferenceCatalogModel providerDisplayName(String providerDisplayName) =>
      this(providerDisplayName: providerDisplayName);

  @override
  TeamInferenceCatalogModel source_(
    TeamInferenceCatalogModelSource_Enum source_,
  ) => this(source_: source_);

  @override
  TeamInferenceCatalogModel routingPlane(InferenceRoutingPlane routingPlane) =>
      this(routingPlane: routingPlane);

  @override
  TeamInferenceCatalogModel enabled(bool enabled) => this(enabled: enabled);

  @override
  TeamInferenceCatalogModel keyId(String? keyId) => this(keyId: keyId);

  @override
  TeamInferenceCatalogModel keyLabel(String? keyLabel) =>
      this(keyLabel: keyLabel);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamInferenceCatalogModel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamInferenceCatalogModel(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamInferenceCatalogModel call({
    Object? modelRef = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? provider = const $CopyWithPlaceholder(),
    Object? providerDisplayName = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? routingPlane = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? keyId = const $CopyWithPlaceholder(),
    Object? keyLabel = const $CopyWithPlaceholder(),
  }) {
    return TeamInferenceCatalogModel(
      modelRef: modelRef == const $CopyWithPlaceholder()
          ? _value.modelRef
          // ignore: cast_nullable_to_non_nullable
          : modelRef as String,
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
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as TeamInferenceCatalogModelSource_Enum,
      routingPlane: routingPlane == const $CopyWithPlaceholder()
          ? _value.routingPlane
          // ignore: cast_nullable_to_non_nullable
          : routingPlane as InferenceRoutingPlane,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      keyId: keyId == const $CopyWithPlaceholder()
          ? _value.keyId
          // ignore: cast_nullable_to_non_nullable
          : keyId as String?,
      keyLabel: keyLabel == const $CopyWithPlaceholder()
          ? _value.keyLabel
          // ignore: cast_nullable_to_non_nullable
          : keyLabel as String?,
    );
  }
}

extension $TeamInferenceCatalogModelCopyWith on TeamInferenceCatalogModel {
  /// Returns a callable class that can be used as follows: `instanceOfTeamInferenceCatalogModel.copyWith(...)` or like so:`instanceOfTeamInferenceCatalogModel.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamInferenceCatalogModelCWProxy get copyWith =>
      _$TeamInferenceCatalogModelCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamInferenceCatalogModel _$TeamInferenceCatalogModelFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TeamInferenceCatalogModel',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'model_ref',
        'display_name',
        'provider',
        'provider_display_name',
        'source',
        'routing_plane',
        'enabled',
      ],
    );
    final val = TeamInferenceCatalogModel(
      modelRef: $checkedConvert('model_ref', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      provider: $checkedConvert('provider', (v) => v as String),
      providerDisplayName: $checkedConvert(
        'provider_display_name',
        (v) => v as String,
      ),
      source_: $checkedConvert(
        'source',
        (v) => $enumDecode(_$TeamInferenceCatalogModelSource_EnumEnumMap, v),
      ),
      routingPlane: $checkedConvert(
        'routing_plane',
        (v) => $enumDecode(_$InferenceRoutingPlaneEnumMap, v),
      ),
      enabled: $checkedConvert('enabled', (v) => v as bool),
      keyId: $checkedConvert('key_id', (v) => v as String?),
      keyLabel: $checkedConvert('key_label', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'modelRef': 'model_ref',
    'displayName': 'display_name',
    'providerDisplayName': 'provider_display_name',
    'source_': 'source',
    'routingPlane': 'routing_plane',
    'keyId': 'key_id',
    'keyLabel': 'key_label',
  },
);

Map<String, dynamic> _$TeamInferenceCatalogModelToJson(
  TeamInferenceCatalogModel instance,
) => <String, dynamic>{
  'model_ref': instance.modelRef,
  'display_name': instance.displayName,
  'provider': instance.provider,
  'provider_display_name': instance.providerDisplayName,
  'source': _$TeamInferenceCatalogModelSource_EnumEnumMap[instance.source_]!,
  'routing_plane': _$InferenceRoutingPlaneEnumMap[instance.routingPlane]!,
  'enabled': instance.enabled,
  'key_id': ?instance.keyId,
  'key_label': ?instance.keyLabel,
};

const _$TeamInferenceCatalogModelSource_EnumEnumMap = {
  TeamInferenceCatalogModelSource_Enum.hugoInference: 'hugo_inference',
  TeamInferenceCatalogModelSource_Enum.teamByok: 'team_byok',
};

const _$InferenceRoutingPlaneEnumMap = {
  InferenceRoutingPlane.cloudBifrost: 'cloud_bifrost',
  InferenceRoutingPlane.directProvider: 'direct_provider',
};
