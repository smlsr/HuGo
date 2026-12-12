// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_otel_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOtelStatusCWProxy {
  PlatformOtelStatus service(String? service);

  PlatformOtelStatus health(String? health);

  PlatformOtelStatus exporterMode(String? exporterMode);

  PlatformOtelStatus projectId(String? projectId);

  PlatformOtelStatus reloadMode(String? reloadMode);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelStatus call({
    String? service,
    String? health,
    String? exporterMode,
    String? projectId,
    String? reloadMode,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOtelStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOtelStatus.copyWith.fieldName(...)`
class _$PlatformOtelStatusCWProxyImpl implements _$PlatformOtelStatusCWProxy {
  const _$PlatformOtelStatusCWProxyImpl(this._value);

  final PlatformOtelStatus _value;

  @override
  PlatformOtelStatus service(String? service) => this(service: service);

  @override
  PlatformOtelStatus health(String? health) => this(health: health);

  @override
  PlatformOtelStatus exporterMode(String? exporterMode) =>
      this(exporterMode: exporterMode);

  @override
  PlatformOtelStatus projectId(String? projectId) => this(projectId: projectId);

  @override
  PlatformOtelStatus reloadMode(String? reloadMode) =>
      this(reloadMode: reloadMode);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelStatus call({
    Object? service = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? exporterMode = const $CopyWithPlaceholder(),
    Object? projectId = const $CopyWithPlaceholder(),
    Object? reloadMode = const $CopyWithPlaceholder(),
  }) {
    return PlatformOtelStatus(
      service: service == const $CopyWithPlaceholder()
          ? _value.service
          // ignore: cast_nullable_to_non_nullable
          : service as String?,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String?,
      exporterMode: exporterMode == const $CopyWithPlaceholder()
          ? _value.exporterMode
          // ignore: cast_nullable_to_non_nullable
          : exporterMode as String?,
      projectId: projectId == const $CopyWithPlaceholder()
          ? _value.projectId
          // ignore: cast_nullable_to_non_nullable
          : projectId as String?,
      reloadMode: reloadMode == const $CopyWithPlaceholder()
          ? _value.reloadMode
          // ignore: cast_nullable_to_non_nullable
          : reloadMode as String?,
    );
  }
}

extension $PlatformOtelStatusCopyWith on PlatformOtelStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOtelStatus.copyWith(...)` or like so:`instanceOfPlatformOtelStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOtelStatusCWProxy get copyWith =>
      _$PlatformOtelStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOtelStatus _$PlatformOtelStatusFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PlatformOtelStatus',
      json,
      ($checkedConvert) {
        final val = PlatformOtelStatus(
          service: $checkedConvert('service', (v) => v as String?),
          health: $checkedConvert('health', (v) => v as String?),
          exporterMode: $checkedConvert('exporter_mode', (v) => v as String?),
          projectId: $checkedConvert('project_id', (v) => v as String?),
          reloadMode: $checkedConvert('reload_mode', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'exporterMode': 'exporter_mode',
        'projectId': 'project_id',
        'reloadMode': 'reload_mode',
      },
    );

Map<String, dynamic> _$PlatformOtelStatusToJson(PlatformOtelStatus instance) =>
    <String, dynamic>{
      'service': ?instance.service,
      'health': ?instance.health,
      'exporter_mode': ?instance.exporterMode,
      'project_id': ?instance.projectId,
      'reload_mode': ?instance.reloadMode,
    };
