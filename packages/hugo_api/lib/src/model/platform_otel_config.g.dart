// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_otel_config.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOtelConfigCWProxy {
  PlatformOtelConfig revision(String? revision);

  PlatformOtelConfig configText(String? configText);

  PlatformOtelConfig exporterMode(String? exporterMode);

  PlatformOtelConfig projectId(String? projectId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelConfig call({
    String? revision,
    String? configText,
    String? exporterMode,
    String? projectId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOtelConfig.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOtelConfig.copyWith.fieldName(...)`
class _$PlatformOtelConfigCWProxyImpl implements _$PlatformOtelConfigCWProxy {
  const _$PlatformOtelConfigCWProxyImpl(this._value);

  final PlatformOtelConfig _value;

  @override
  PlatformOtelConfig revision(String? revision) => this(revision: revision);

  @override
  PlatformOtelConfig configText(String? configText) =>
      this(configText: configText);

  @override
  PlatformOtelConfig exporterMode(String? exporterMode) =>
      this(exporterMode: exporterMode);

  @override
  PlatformOtelConfig projectId(String? projectId) => this(projectId: projectId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelConfig(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelConfig(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelConfig call({
    Object? revision = const $CopyWithPlaceholder(),
    Object? configText = const $CopyWithPlaceholder(),
    Object? exporterMode = const $CopyWithPlaceholder(),
    Object? projectId = const $CopyWithPlaceholder(),
  }) {
    return PlatformOtelConfig(
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as String?,
      configText: configText == const $CopyWithPlaceholder()
          ? _value.configText
          // ignore: cast_nullable_to_non_nullable
          : configText as String?,
      exporterMode: exporterMode == const $CopyWithPlaceholder()
          ? _value.exporterMode
          // ignore: cast_nullable_to_non_nullable
          : exporterMode as String?,
      projectId: projectId == const $CopyWithPlaceholder()
          ? _value.projectId
          // ignore: cast_nullable_to_non_nullable
          : projectId as String?,
    );
  }
}

extension $PlatformOtelConfigCopyWith on PlatformOtelConfig {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOtelConfig.copyWith(...)` or like so:`instanceOfPlatformOtelConfig.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOtelConfigCWProxy get copyWith =>
      _$PlatformOtelConfigCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOtelConfig _$PlatformOtelConfigFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformOtelConfig',
      json,
      ($checkedConvert) {
        final val = PlatformOtelConfig(
          revision: $checkedConvert('revision', (v) => v as String?),
          configText: $checkedConvert('config_text', (v) => v as String?),
          exporterMode: $checkedConvert('exporter_mode', (v) => v as String?),
          projectId: $checkedConvert('project_id', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'configText': 'config_text',
        'exporterMode': 'exporter_mode',
        'projectId': 'project_id',
      },
    );

Map<String, dynamic> _$PlatformOtelConfigToJson(PlatformOtelConfig instance) =>
    <String, dynamic>{
      'revision': ?instance.revision,
      'config_text': ?instance.configText,
      'exporter_mode': ?instance.exporterMode,
      'project_id': ?instance.projectId,
    };
