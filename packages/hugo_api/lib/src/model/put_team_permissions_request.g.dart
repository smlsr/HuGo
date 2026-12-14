// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_team_permissions_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutTeamPermissionsRequestCWProxy {
  PutTeamPermissionsRequest allowPersonalMcp(bool? allowPersonalMcp);

  PutTeamPermissionsRequest mcpAllowlist(List<String>? mcpAllowlist);

  PutTeamPermissionsRequest allowPersonalIntegrations(
    bool? allowPersonalIntegrations,
  );

  PutTeamPermissionsRequest allowPersonalSkills(bool? allowPersonalSkills);

  PutTeamPermissionsRequest allowPersonalPlugins(bool? allowPersonalPlugins);

  PutTeamPermissionsRequest allowPersonalByok(bool? allowPersonalByok);

  PutTeamPermissionsRequest cloudInferenceEnabled(bool? cloudInferenceEnabled);

  PutTeamPermissionsRequest allowedModels(List<String>? allowedModels);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutTeamPermissionsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutTeamPermissionsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutTeamPermissionsRequest call({
    bool? allowPersonalMcp,
    List<String>? mcpAllowlist,
    bool? allowPersonalIntegrations,
    bool? allowPersonalSkills,
    bool? allowPersonalPlugins,
    bool? allowPersonalByok,
    bool? cloudInferenceEnabled,
    List<String>? allowedModels,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutTeamPermissionsRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutTeamPermissionsRequest.copyWith.fieldName(...)`
class _$PutTeamPermissionsRequestCWProxyImpl
    implements _$PutTeamPermissionsRequestCWProxy {
  const _$PutTeamPermissionsRequestCWProxyImpl(this._value);

  final PutTeamPermissionsRequest _value;

  @override
  PutTeamPermissionsRequest allowPersonalMcp(bool? allowPersonalMcp) =>
      this(allowPersonalMcp: allowPersonalMcp);

  @override
  PutTeamPermissionsRequest mcpAllowlist(List<String>? mcpAllowlist) =>
      this(mcpAllowlist: mcpAllowlist);

  @override
  PutTeamPermissionsRequest allowPersonalIntegrations(
    bool? allowPersonalIntegrations,
  ) => this(allowPersonalIntegrations: allowPersonalIntegrations);

  @override
  PutTeamPermissionsRequest allowPersonalSkills(bool? allowPersonalSkills) =>
      this(allowPersonalSkills: allowPersonalSkills);

  @override
  PutTeamPermissionsRequest allowPersonalPlugins(bool? allowPersonalPlugins) =>
      this(allowPersonalPlugins: allowPersonalPlugins);

  @override
  PutTeamPermissionsRequest allowPersonalByok(bool? allowPersonalByok) =>
      this(allowPersonalByok: allowPersonalByok);

  @override
  PutTeamPermissionsRequest cloudInferenceEnabled(
    bool? cloudInferenceEnabled,
  ) => this(cloudInferenceEnabled: cloudInferenceEnabled);

  @override
  PutTeamPermissionsRequest allowedModels(List<String>? allowedModels) =>
      this(allowedModels: allowedModels);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutTeamPermissionsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutTeamPermissionsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutTeamPermissionsRequest call({
    Object? allowPersonalMcp = const $CopyWithPlaceholder(),
    Object? mcpAllowlist = const $CopyWithPlaceholder(),
    Object? allowPersonalIntegrations = const $CopyWithPlaceholder(),
    Object? allowPersonalSkills = const $CopyWithPlaceholder(),
    Object? allowPersonalPlugins = const $CopyWithPlaceholder(),
    Object? allowPersonalByok = const $CopyWithPlaceholder(),
    Object? cloudInferenceEnabled = const $CopyWithPlaceholder(),
    Object? allowedModels = const $CopyWithPlaceholder(),
  }) {
    return PutTeamPermissionsRequest(
      allowPersonalMcp: allowPersonalMcp == const $CopyWithPlaceholder()
          ? _value.allowPersonalMcp
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalMcp as bool?,
      mcpAllowlist: mcpAllowlist == const $CopyWithPlaceholder()
          ? _value.mcpAllowlist
          // ignore: cast_nullable_to_non_nullable
          : mcpAllowlist as List<String>?,
      allowPersonalIntegrations:
          allowPersonalIntegrations == const $CopyWithPlaceholder()
          ? _value.allowPersonalIntegrations
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalIntegrations as bool?,
      allowPersonalSkills: allowPersonalSkills == const $CopyWithPlaceholder()
          ? _value.allowPersonalSkills
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalSkills as bool?,
      allowPersonalPlugins: allowPersonalPlugins == const $CopyWithPlaceholder()
          ? _value.allowPersonalPlugins
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalPlugins as bool?,
      allowPersonalByok: allowPersonalByok == const $CopyWithPlaceholder()
          ? _value.allowPersonalByok
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalByok as bool?,
      cloudInferenceEnabled:
          cloudInferenceEnabled == const $CopyWithPlaceholder()
          ? _value.cloudInferenceEnabled
          // ignore: cast_nullable_to_non_nullable
          : cloudInferenceEnabled as bool?,
      allowedModels: allowedModels == const $CopyWithPlaceholder()
          ? _value.allowedModels
          // ignore: cast_nullable_to_non_nullable
          : allowedModels as List<String>?,
    );
  }
}

extension $PutTeamPermissionsRequestCopyWith on PutTeamPermissionsRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutTeamPermissionsRequest.copyWith(...)` or like so:`instanceOfPutTeamPermissionsRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutTeamPermissionsRequestCWProxy get copyWith =>
      _$PutTeamPermissionsRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutTeamPermissionsRequest _$PutTeamPermissionsRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutTeamPermissionsRequest',
  json,
  ($checkedConvert) {
    final val = PutTeamPermissionsRequest(
      allowPersonalMcp: $checkedConvert(
        'allow_personal_mcp',
        (v) => v as bool?,
      ),
      mcpAllowlist: $checkedConvert(
        'mcp_allowlist',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      allowPersonalIntegrations: $checkedConvert(
        'allow_personal_integrations',
        (v) => v as bool?,
      ),
      allowPersonalSkills: $checkedConvert(
        'allow_personal_skills',
        (v) => v as bool?,
      ),
      allowPersonalPlugins: $checkedConvert(
        'allow_personal_plugins',
        (v) => v as bool?,
      ),
      allowPersonalByok: $checkedConvert(
        'allow_personal_byok',
        (v) => v as bool?,
      ),
      cloudInferenceEnabled: $checkedConvert(
        'cloud_inference_enabled',
        (v) => v as bool?,
      ),
      allowedModels: $checkedConvert(
        'allowed_models',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'allowPersonalMcp': 'allow_personal_mcp',
    'mcpAllowlist': 'mcp_allowlist',
    'allowPersonalIntegrations': 'allow_personal_integrations',
    'allowPersonalSkills': 'allow_personal_skills',
    'allowPersonalPlugins': 'allow_personal_plugins',
    'allowPersonalByok': 'allow_personal_byok',
    'cloudInferenceEnabled': 'cloud_inference_enabled',
    'allowedModels': 'allowed_models',
  },
);

Map<String, dynamic> _$PutTeamPermissionsRequestToJson(
  PutTeamPermissionsRequest instance,
) => <String, dynamic>{
  'allow_personal_mcp': ?instance.allowPersonalMcp,
  'mcp_allowlist': ?instance.mcpAllowlist,
  'allow_personal_integrations': ?instance.allowPersonalIntegrations,
  'allow_personal_skills': ?instance.allowPersonalSkills,
  'allow_personal_plugins': ?instance.allowPersonalPlugins,
  'allow_personal_byok': ?instance.allowPersonalByok,
  'cloud_inference_enabled': ?instance.cloudInferenceEnabled,
  'allowed_models': ?instance.allowedModels,
};
