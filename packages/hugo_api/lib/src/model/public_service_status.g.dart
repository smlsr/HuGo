// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_service_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicServiceStatusCWProxy {
  PublicServiceStatus id(String id);

  PublicServiceStatus displayName(String displayName);

  PublicServiceStatus area(String area);

  PublicServiceStatus role(String role);

  PublicServiceStatus optional(bool optional);

  PublicServiceStatus status(PublicServiceHealthStatus status);

  PublicServiceStatus version(String version);

  PublicServiceStatus parity(PublicServiceParity parity);

  PublicServiceStatus latencyMs(int latencyMs);

  PublicServiceStatus uptimeSeconds(int uptimeSeconds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicServiceStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicServiceStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicServiceStatus call({
    String id,
    String displayName,
    String area,
    String role,
    bool optional,
    PublicServiceHealthStatus status,
    String version,
    PublicServiceParity parity,
    int latencyMs,
    int uptimeSeconds,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicServiceStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicServiceStatus.copyWith.fieldName(...)`
class _$PublicServiceStatusCWProxyImpl implements _$PublicServiceStatusCWProxy {
  const _$PublicServiceStatusCWProxyImpl(this._value);

  final PublicServiceStatus _value;

  @override
  PublicServiceStatus id(String id) => this(id: id);

  @override
  PublicServiceStatus displayName(String displayName) =>
      this(displayName: displayName);

  @override
  PublicServiceStatus area(String area) => this(area: area);

  @override
  PublicServiceStatus role(String role) => this(role: role);

  @override
  PublicServiceStatus optional(bool optional) => this(optional: optional);

  @override
  PublicServiceStatus status(PublicServiceHealthStatus status) =>
      this(status: status);

  @override
  PublicServiceStatus version(String version) => this(version: version);

  @override
  PublicServiceStatus parity(PublicServiceParity parity) =>
      this(parity: parity);

  @override
  PublicServiceStatus latencyMs(int latencyMs) => this(latencyMs: latencyMs);

  @override
  PublicServiceStatus uptimeSeconds(int uptimeSeconds) =>
      this(uptimeSeconds: uptimeSeconds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicServiceStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicServiceStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicServiceStatus call({
    Object? id = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? area = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
    Object? optional = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? parity = const $CopyWithPlaceholder(),
    Object? latencyMs = const $CopyWithPlaceholder(),
    Object? uptimeSeconds = const $CopyWithPlaceholder(),
  }) {
    return PublicServiceStatus(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      area: area == const $CopyWithPlaceholder()
          ? _value.area
          // ignore: cast_nullable_to_non_nullable
          : area as String,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as String,
      optional: optional == const $CopyWithPlaceholder()
          ? _value.optional
          // ignore: cast_nullable_to_non_nullable
          : optional as bool,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PublicServiceHealthStatus,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String,
      parity: parity == const $CopyWithPlaceholder()
          ? _value.parity
          // ignore: cast_nullable_to_non_nullable
          : parity as PublicServiceParity,
      latencyMs: latencyMs == const $CopyWithPlaceholder()
          ? _value.latencyMs
          // ignore: cast_nullable_to_non_nullable
          : latencyMs as int,
      uptimeSeconds: uptimeSeconds == const $CopyWithPlaceholder()
          ? _value.uptimeSeconds
          // ignore: cast_nullable_to_non_nullable
          : uptimeSeconds as int,
    );
  }
}

extension $PublicServiceStatusCopyWith on PublicServiceStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPublicServiceStatus.copyWith(...)` or like so:`instanceOfPublicServiceStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicServiceStatusCWProxy get copyWith =>
      _$PublicServiceStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicServiceStatus _$PublicServiceStatusFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PublicServiceStatus', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const [
          'id',
          'displayName',
          'area',
          'role',
          'optional',
          'status',
          'version',
          'parity',
          'latencyMs',
          'uptimeSeconds',
        ],
      );
      final val = PublicServiceStatus(
        id: $checkedConvert('id', (v) => v as String),
        displayName: $checkedConvert('displayName', (v) => v as String),
        area: $checkedConvert('area', (v) => v as String),
        role: $checkedConvert('role', (v) => v as String),
        optional: $checkedConvert('optional', (v) => v as bool),
        status: $checkedConvert(
          'status',
          (v) => $enumDecode(_$PublicServiceHealthStatusEnumMap, v),
        ),
        version: $checkedConvert('version', (v) => v as String),
        parity: $checkedConvert(
          'parity',
          (v) => $enumDecode(_$PublicServiceParityEnumMap, v),
        ),
        latencyMs: $checkedConvert('latencyMs', (v) => (v as num).toInt()),
        uptimeSeconds: $checkedConvert(
          'uptimeSeconds',
          (v) => (v as num).toInt(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$PublicServiceStatusToJson(
  PublicServiceStatus instance,
) => <String, dynamic>{
  'id': instance.id,
  'displayName': instance.displayName,
  'area': instance.area,
  'role': instance.role,
  'optional': instance.optional,
  'status': _$PublicServiceHealthStatusEnumMap[instance.status]!,
  'version': instance.version,
  'parity': _$PublicServiceParityEnumMap[instance.parity]!,
  'latencyMs': instance.latencyMs,
  'uptimeSeconds': instance.uptimeSeconds,
};

const _$PublicServiceHealthStatusEnumMap = {
  PublicServiceHealthStatus.operational: 'operational',
  PublicServiceHealthStatus.degraded: 'degraded',
  PublicServiceHealthStatus.down: 'down',
};

const _$PublicServiceParityEnumMap = {
  PublicServiceParity.synced: 'synced',
  PublicServiceParity.drift: 'drift',
};
