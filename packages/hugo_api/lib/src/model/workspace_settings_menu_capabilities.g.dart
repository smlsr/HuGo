// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'workspace_settings_menu_capabilities.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$WorkspaceSettingsMenuCapabilitiesCWProxy {
  WorkspaceSettingsMenuCapabilities skills(SettingsMenuItemCapability skills);

  WorkspaceSettingsMenuCapabilities plugins(SettingsMenuItemCapability plugins);

  WorkspaceSettingsMenuCapabilities mcp(SettingsMenuItemCapability mcp);

  WorkspaceSettingsMenuCapabilities integrations(
    SettingsMenuItemCapability integrations,
  );

  WorkspaceSettingsMenuCapabilities models(SettingsMenuItemCapability models);

  WorkspaceSettingsMenuCapabilities byok(SettingsMenuItemCapability byok);

  WorkspaceSettingsMenuCapabilities prompts(SettingsMenuItemCapability prompts);

  WorkspaceSettingsMenuCapabilities storage(SettingsMenuItemCapability storage);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `WorkspaceSettingsMenuCapabilities(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// WorkspaceSettingsMenuCapabilities(...).copyWith(id: 12, name: "My name")
  /// ````
  WorkspaceSettingsMenuCapabilities call({
    SettingsMenuItemCapability skills,
    SettingsMenuItemCapability plugins,
    SettingsMenuItemCapability mcp,
    SettingsMenuItemCapability integrations,
    SettingsMenuItemCapability models,
    SettingsMenuItemCapability byok,
    SettingsMenuItemCapability prompts,
    SettingsMenuItemCapability storage,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfWorkspaceSettingsMenuCapabilities.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfWorkspaceSettingsMenuCapabilities.copyWith.fieldName(...)`
class _$WorkspaceSettingsMenuCapabilitiesCWProxyImpl
    implements _$WorkspaceSettingsMenuCapabilitiesCWProxy {
  const _$WorkspaceSettingsMenuCapabilitiesCWProxyImpl(this._value);

  final WorkspaceSettingsMenuCapabilities _value;

  @override
  WorkspaceSettingsMenuCapabilities skills(SettingsMenuItemCapability skills) =>
      this(skills: skills);

  @override
  WorkspaceSettingsMenuCapabilities plugins(
    SettingsMenuItemCapability plugins,
  ) => this(plugins: plugins);

  @override
  WorkspaceSettingsMenuCapabilities mcp(SettingsMenuItemCapability mcp) =>
      this(mcp: mcp);

  @override
  WorkspaceSettingsMenuCapabilities integrations(
    SettingsMenuItemCapability integrations,
  ) => this(integrations: integrations);

  @override
  WorkspaceSettingsMenuCapabilities models(SettingsMenuItemCapability models) =>
      this(models: models);

  @override
  WorkspaceSettingsMenuCapabilities byok(SettingsMenuItemCapability byok) =>
      this(byok: byok);

  @override
  WorkspaceSettingsMenuCapabilities prompts(
    SettingsMenuItemCapability prompts,
  ) => this(prompts: prompts);

  @override
  WorkspaceSettingsMenuCapabilities storage(
    SettingsMenuItemCapability storage,
  ) => this(storage: storage);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `WorkspaceSettingsMenuCapabilities(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// WorkspaceSettingsMenuCapabilities(...).copyWith(id: 12, name: "My name")
  /// ````
  WorkspaceSettingsMenuCapabilities call({
    Object? skills = const $CopyWithPlaceholder(),
    Object? plugins = const $CopyWithPlaceholder(),
    Object? mcp = const $CopyWithPlaceholder(),
    Object? integrations = const $CopyWithPlaceholder(),
    Object? models = const $CopyWithPlaceholder(),
    Object? byok = const $CopyWithPlaceholder(),
    Object? prompts = const $CopyWithPlaceholder(),
    Object? storage = const $CopyWithPlaceholder(),
  }) {
    return WorkspaceSettingsMenuCapabilities(
      skills: skills == const $CopyWithPlaceholder()
          ? _value.skills
          // ignore: cast_nullable_to_non_nullable
          : skills as SettingsMenuItemCapability,
      plugins: plugins == const $CopyWithPlaceholder()
          ? _value.plugins
          // ignore: cast_nullable_to_non_nullable
          : plugins as SettingsMenuItemCapability,
      mcp: mcp == const $CopyWithPlaceholder()
          ? _value.mcp
          // ignore: cast_nullable_to_non_nullable
          : mcp as SettingsMenuItemCapability,
      integrations: integrations == const $CopyWithPlaceholder()
          ? _value.integrations
          // ignore: cast_nullable_to_non_nullable
          : integrations as SettingsMenuItemCapability,
      models: models == const $CopyWithPlaceholder()
          ? _value.models
          // ignore: cast_nullable_to_non_nullable
          : models as SettingsMenuItemCapability,
      byok: byok == const $CopyWithPlaceholder()
          ? _value.byok
          // ignore: cast_nullable_to_non_nullable
          : byok as SettingsMenuItemCapability,
      prompts: prompts == const $CopyWithPlaceholder()
          ? _value.prompts
          // ignore: cast_nullable_to_non_nullable
          : prompts as SettingsMenuItemCapability,
      storage: storage == const $CopyWithPlaceholder()
          ? _value.storage
          // ignore: cast_nullable_to_non_nullable
          : storage as SettingsMenuItemCapability,
    );
  }
}

extension $WorkspaceSettingsMenuCapabilitiesCopyWith
    on WorkspaceSettingsMenuCapabilities {
  /// Returns a callable class that can be used as follows: `instanceOfWorkspaceSettingsMenuCapabilities.copyWith(...)` or like so:`instanceOfWorkspaceSettingsMenuCapabilities.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$WorkspaceSettingsMenuCapabilitiesCWProxy get copyWith =>
      _$WorkspaceSettingsMenuCapabilitiesCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

WorkspaceSettingsMenuCapabilities _$WorkspaceSettingsMenuCapabilitiesFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('WorkspaceSettingsMenuCapabilities', json, (
  $checkedConvert,
) {
  $checkKeys(
    json,
    requiredKeys: const [
      'skills',
      'plugins',
      'mcp',
      'integrations',
      'models',
      'byok',
      'prompts',
      'storage',
    ],
  );
  final val = WorkspaceSettingsMenuCapabilities(
    skills: $checkedConvert(
      'skills',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
    plugins: $checkedConvert(
      'plugins',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
    mcp: $checkedConvert(
      'mcp',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
    integrations: $checkedConvert(
      'integrations',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
    models: $checkedConvert(
      'models',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
    byok: $checkedConvert(
      'byok',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
    prompts: $checkedConvert(
      'prompts',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
    storage: $checkedConvert(
      'storage',
      (v) => SettingsMenuItemCapability.fromJson(v as Map<String, dynamic>),
    ),
  );
  return val;
});

Map<String, dynamic> _$WorkspaceSettingsMenuCapabilitiesToJson(
  WorkspaceSettingsMenuCapabilities instance,
) => <String, dynamic>{
  'skills': instance.skills.toJson(),
  'plugins': instance.plugins.toJson(),
  'mcp': instance.mcp.toJson(),
  'integrations': instance.integrations.toJson(),
  'models': instance.models.toJson(),
  'byok': instance.byok.toJson(),
  'prompts': instance.prompts.toJson(),
  'storage': instance.storage.toJson(),
};
