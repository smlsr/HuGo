// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_platform_maintenance_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutPlatformMaintenanceRequestCWProxy {
  PutPlatformMaintenanceRequest maintenanceMode(bool? maintenanceMode);

  PutPlatformMaintenanceRequest drainAction(String? drainAction);

  PutPlatformMaintenanceRequest drainState(String? drainState);

  PutPlatformMaintenanceRequest cacheAction(String? cacheAction);

  PutPlatformMaintenanceRequest cacheState(String? cacheState);

  PutPlatformMaintenanceRequest fleetHealth(String? fleetHealth);

  PutPlatformMaintenanceRequest reason(String? reason);

  PutPlatformMaintenanceRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformMaintenanceRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformMaintenanceRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformMaintenanceRequest call({
    bool? maintenanceMode,
    String? drainAction,
    String? drainState,
    String? cacheAction,
    String? cacheState,
    String? fleetHealth,
    String? reason,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutPlatformMaintenanceRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutPlatformMaintenanceRequest.copyWith.fieldName(...)`
class _$PutPlatformMaintenanceRequestCWProxyImpl
    implements _$PutPlatformMaintenanceRequestCWProxy {
  const _$PutPlatformMaintenanceRequestCWProxyImpl(this._value);

  final PutPlatformMaintenanceRequest _value;

  @override
  PutPlatformMaintenanceRequest maintenanceMode(bool? maintenanceMode) =>
      this(maintenanceMode: maintenanceMode);

  @override
  PutPlatformMaintenanceRequest drainAction(String? drainAction) =>
      this(drainAction: drainAction);

  @override
  PutPlatformMaintenanceRequest drainState(String? drainState) =>
      this(drainState: drainState);

  @override
  PutPlatformMaintenanceRequest cacheAction(String? cacheAction) =>
      this(cacheAction: cacheAction);

  @override
  PutPlatformMaintenanceRequest cacheState(String? cacheState) =>
      this(cacheState: cacheState);

  @override
  PutPlatformMaintenanceRequest fleetHealth(String? fleetHealth) =>
      this(fleetHealth: fleetHealth);

  @override
  PutPlatformMaintenanceRequest reason(String? reason) => this(reason: reason);

  @override
  PutPlatformMaintenanceRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformMaintenanceRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformMaintenanceRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformMaintenanceRequest call({
    Object? maintenanceMode = const $CopyWithPlaceholder(),
    Object? drainAction = const $CopyWithPlaceholder(),
    Object? drainState = const $CopyWithPlaceholder(),
    Object? cacheAction = const $CopyWithPlaceholder(),
    Object? cacheState = const $CopyWithPlaceholder(),
    Object? fleetHealth = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return PutPlatformMaintenanceRequest(
      maintenanceMode: maintenanceMode == const $CopyWithPlaceholder()
          ? _value.maintenanceMode
          // ignore: cast_nullable_to_non_nullable
          : maintenanceMode as bool?,
      drainAction: drainAction == const $CopyWithPlaceholder()
          ? _value.drainAction
          // ignore: cast_nullable_to_non_nullable
          : drainAction as String?,
      drainState: drainState == const $CopyWithPlaceholder()
          ? _value.drainState
          // ignore: cast_nullable_to_non_nullable
          : drainState as String?,
      cacheAction: cacheAction == const $CopyWithPlaceholder()
          ? _value.cacheAction
          // ignore: cast_nullable_to_non_nullable
          : cacheAction as String?,
      cacheState: cacheState == const $CopyWithPlaceholder()
          ? _value.cacheState
          // ignore: cast_nullable_to_non_nullable
          : cacheState as String?,
      fleetHealth: fleetHealth == const $CopyWithPlaceholder()
          ? _value.fleetHealth
          // ignore: cast_nullable_to_non_nullable
          : fleetHealth as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $PutPlatformMaintenanceRequestCopyWith
    on PutPlatformMaintenanceRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutPlatformMaintenanceRequest.copyWith(...)` or like so:`instanceOfPutPlatformMaintenanceRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutPlatformMaintenanceRequestCWProxy get copyWith =>
      _$PutPlatformMaintenanceRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutPlatformMaintenanceRequest _$PutPlatformMaintenanceRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutPlatformMaintenanceRequest',
  json,
  ($checkedConvert) {
    final val = PutPlatformMaintenanceRequest(
      maintenanceMode: $checkedConvert('maintenance_mode', (v) => v as bool?),
      drainAction: $checkedConvert('drain_action', (v) => v as String?),
      drainState: $checkedConvert('drain_state', (v) => v as String?),
      cacheAction: $checkedConvert('cache_action', (v) => v as String?),
      cacheState: $checkedConvert('cache_state', (v) => v as String?),
      fleetHealth: $checkedConvert('fleet_health', (v) => v as String?),
      reason: $checkedConvert('reason', (v) => v as String?),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'maintenanceMode': 'maintenance_mode',
    'drainAction': 'drain_action',
    'drainState': 'drain_state',
    'cacheAction': 'cache_action',
    'cacheState': 'cache_state',
    'fleetHealth': 'fleet_health',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$PutPlatformMaintenanceRequestToJson(
  PutPlatformMaintenanceRequest instance,
) => <String, dynamic>{
  'maintenance_mode': ?instance.maintenanceMode,
  'drain_action': ?instance.drainAction,
  'drain_state': ?instance.drainState,
  'cache_action': ?instance.cacheAction,
  'cache_state': ?instance.cacheState,
  'fleet_health': ?instance.fleetHealth,
  'reason': ?instance.reason,
  'expected_version': ?instance.expectedVersion,
};
