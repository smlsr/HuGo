// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_maintenance_state.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformMaintenanceStateCWProxy {
  PlatformMaintenanceState maintenanceMode(bool? maintenanceMode);

  PlatformMaintenanceState drainState(String? drainState);

  PlatformMaintenanceState cacheState(String? cacheState);

  PlatformMaintenanceState fleetVersion(String? fleetVersion);

  PlatformMaintenanceState fleetHealth(String? fleetHealth);

  PlatformMaintenanceState reason(String? reason);

  PlatformMaintenanceState updatedBy(String? updatedBy);

  PlatformMaintenanceState version(int? version);

  PlatformMaintenanceState auditId(String? auditId);

  PlatformMaintenanceState updatedAt(DateTime? updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformMaintenanceState(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformMaintenanceState(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformMaintenanceState call({
    bool? maintenanceMode,
    String? drainState,
    String? cacheState,
    String? fleetVersion,
    String? fleetHealth,
    String? reason,
    String? updatedBy,
    int? version,
    String? auditId,
    DateTime? updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformMaintenanceState.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformMaintenanceState.copyWith.fieldName(...)`
class _$PlatformMaintenanceStateCWProxyImpl
    implements _$PlatformMaintenanceStateCWProxy {
  const _$PlatformMaintenanceStateCWProxyImpl(this._value);

  final PlatformMaintenanceState _value;

  @override
  PlatformMaintenanceState maintenanceMode(bool? maintenanceMode) =>
      this(maintenanceMode: maintenanceMode);

  @override
  PlatformMaintenanceState drainState(String? drainState) =>
      this(drainState: drainState);

  @override
  PlatformMaintenanceState cacheState(String? cacheState) =>
      this(cacheState: cacheState);

  @override
  PlatformMaintenanceState fleetVersion(String? fleetVersion) =>
      this(fleetVersion: fleetVersion);

  @override
  PlatformMaintenanceState fleetHealth(String? fleetHealth) =>
      this(fleetHealth: fleetHealth);

  @override
  PlatformMaintenanceState reason(String? reason) => this(reason: reason);

  @override
  PlatformMaintenanceState updatedBy(String? updatedBy) =>
      this(updatedBy: updatedBy);

  @override
  PlatformMaintenanceState version(int? version) => this(version: version);

  @override
  PlatformMaintenanceState auditId(String? auditId) => this(auditId: auditId);

  @override
  PlatformMaintenanceState updatedAt(DateTime? updatedAt) =>
      this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformMaintenanceState(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformMaintenanceState(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformMaintenanceState call({
    Object? maintenanceMode = const $CopyWithPlaceholder(),
    Object? drainState = const $CopyWithPlaceholder(),
    Object? cacheState = const $CopyWithPlaceholder(),
    Object? fleetVersion = const $CopyWithPlaceholder(),
    Object? fleetHealth = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? auditId = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return PlatformMaintenanceState(
      maintenanceMode: maintenanceMode == const $CopyWithPlaceholder()
          ? _value.maintenanceMode
          // ignore: cast_nullable_to_non_nullable
          : maintenanceMode as bool?,
      drainState: drainState == const $CopyWithPlaceholder()
          ? _value.drainState
          // ignore: cast_nullable_to_non_nullable
          : drainState as String?,
      cacheState: cacheState == const $CopyWithPlaceholder()
          ? _value.cacheState
          // ignore: cast_nullable_to_non_nullable
          : cacheState as String?,
      fleetVersion: fleetVersion == const $CopyWithPlaceholder()
          ? _value.fleetVersion
          // ignore: cast_nullable_to_non_nullable
          : fleetVersion as String?,
      fleetHealth: fleetHealth == const $CopyWithPlaceholder()
          ? _value.fleetHealth
          // ignore: cast_nullable_to_non_nullable
          : fleetHealth as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      auditId: auditId == const $CopyWithPlaceholder()
          ? _value.auditId
          // ignore: cast_nullable_to_non_nullable
          : auditId as String?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
    );
  }
}

extension $PlatformMaintenanceStateCopyWith on PlatformMaintenanceState {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformMaintenanceState.copyWith(...)` or like so:`instanceOfPlatformMaintenanceState.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformMaintenanceStateCWProxy get copyWith =>
      _$PlatformMaintenanceStateCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformMaintenanceState _$PlatformMaintenanceStateFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformMaintenanceState',
  json,
  ($checkedConvert) {
    final val = PlatformMaintenanceState(
      maintenanceMode: $checkedConvert('maintenance_mode', (v) => v as bool?),
      drainState: $checkedConvert('drain_state', (v) => v as String?),
      cacheState: $checkedConvert('cache_state', (v) => v as String?),
      fleetVersion: $checkedConvert('fleet_version', (v) => v as String?),
      fleetHealth: $checkedConvert('fleet_health', (v) => v as String?),
      reason: $checkedConvert('reason', (v) => v as String?),
      updatedBy: $checkedConvert('updated_by', (v) => v as String?),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      auditId: $checkedConvert('audit_id', (v) => v as String?),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'maintenanceMode': 'maintenance_mode',
    'drainState': 'drain_state',
    'cacheState': 'cache_state',
    'fleetVersion': 'fleet_version',
    'fleetHealth': 'fleet_health',
    'updatedBy': 'updated_by',
    'auditId': 'audit_id',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$PlatformMaintenanceStateToJson(
  PlatformMaintenanceState instance,
) => <String, dynamic>{
  'maintenance_mode': ?instance.maintenanceMode,
  'drain_state': ?instance.drainState,
  'cache_state': ?instance.cacheState,
  'fleet_version': ?instance.fleetVersion,
  'fleet_health': ?instance.fleetHealth,
  'reason': ?instance.reason,
  'updated_by': ?instance.updatedBy,
  'version': ?instance.version,
  'audit_id': ?instance.auditId,
  'updated_at': ?instance.updatedAt?.toIso8601String(),
};
