// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_bifrost_config.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformBifrostConfigCWProxy {
  PlatformBifrostConfig revision(String? revision);

  PlatformBifrostConfig configText(String? configText);

  PlatformBifrostConfig googleBackendMode(String? googleBackendMode);

  PlatformBifrostConfig defaultVertexProjectId(String? defaultVertexProjectId);

  PlatformBifrostConfig defaultVertexRegion(String? defaultVertexRegion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostConfig call({
    String? revision,
    String? configText,
    String? googleBackendMode,
    String? defaultVertexProjectId,
    String? defaultVertexRegion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformBifrostConfig.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformBifrostConfig.copyWith.fieldName(...)`
class _$PlatformBifrostConfigCWProxyImpl
    implements _$PlatformBifrostConfigCWProxy {
  const _$PlatformBifrostConfigCWProxyImpl(this._value);

  final PlatformBifrostConfig _value;

  @override
  PlatformBifrostConfig revision(String? revision) => this(revision: revision);

  @override
  PlatformBifrostConfig configText(String? configText) =>
      this(configText: configText);

  @override
  PlatformBifrostConfig googleBackendMode(String? googleBackendMode) =>
      this(googleBackendMode: googleBackendMode);

  @override
  PlatformBifrostConfig defaultVertexProjectId(
    String? defaultVertexProjectId,
  ) => this(defaultVertexProjectId: defaultVertexProjectId);

  @override
  PlatformBifrostConfig defaultVertexRegion(String? defaultVertexRegion) =>
      this(defaultVertexRegion: defaultVertexRegion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformBifrostConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformBifrostConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformBifrostConfig call({
    Object? revision = const $CopyWithPlaceholder(),
    Object? configText = const $CopyWithPlaceholder(),
    Object? googleBackendMode = const $CopyWithPlaceholder(),
    Object? defaultVertexProjectId = const $CopyWithPlaceholder(),
    Object? defaultVertexRegion = const $CopyWithPlaceholder(),
  }) {
    return PlatformBifrostConfig(
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as String?,
      configText: configText == const $CopyWithPlaceholder()
          ? _value.configText
          // ignore: cast_nullable_to_non_nullable
          : configText as String?,
      googleBackendMode: googleBackendMode == const $CopyWithPlaceholder()
          ? _value.googleBackendMode
          // ignore: cast_nullable_to_non_nullable
          : googleBackendMode as String?,
      defaultVertexProjectId:
          defaultVertexProjectId == const $CopyWithPlaceholder()
          ? _value.defaultVertexProjectId
          // ignore: cast_nullable_to_non_nullable
          : defaultVertexProjectId as String?,
      defaultVertexRegion: defaultVertexRegion == const $CopyWithPlaceholder()
          ? _value.defaultVertexRegion
          // ignore: cast_nullable_to_non_nullable
          : defaultVertexRegion as String?,
    );
  }
}

extension $PlatformBifrostConfigCopyWith on PlatformBifrostConfig {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformBifrostConfig.copyWith(...)` or like so:`instanceOfPlatformBifrostConfig.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformBifrostConfigCWProxy get copyWith =>
      _$PlatformBifrostConfigCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformBifrostConfig _$PlatformBifrostConfigFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformBifrostConfig',
  json,
  ($checkedConvert) {
    final val = PlatformBifrostConfig(
      revision: $checkedConvert('revision', (v) => v as String?),
      configText: $checkedConvert('config_text', (v) => v as String?),
      googleBackendMode: $checkedConvert(
        'google_backend_mode',
        (v) => v as String?,
      ),
      defaultVertexProjectId: $checkedConvert(
        'default_vertex_project_id',
        (v) => v as String?,
      ),
      defaultVertexRegion: $checkedConvert(
        'default_vertex_region',
        (v) => v as String?,
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'configText': 'config_text',
    'googleBackendMode': 'google_backend_mode',
    'defaultVertexProjectId': 'default_vertex_project_id',
    'defaultVertexRegion': 'default_vertex_region',
  },
);

Map<String, dynamic> _$PlatformBifrostConfigToJson(
  PlatformBifrostConfig instance,
) => <String, dynamic>{
  'revision': ?instance.revision,
  'config_text': ?instance.configText,
  'google_backend_mode': ?instance.googleBackendMode,
  'default_vertex_project_id': ?instance.defaultVertexProjectId,
  'default_vertex_region': ?instance.defaultVertexRegion,
};
