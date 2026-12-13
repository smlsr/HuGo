// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceCWProxy {
  Device id(String? id);

  Device name(String? name);

  Device kind(String? kind);

  Device version(String? version);

  Device lastSeenAt(DateTime? lastSeenAt);

  Device revokedAt(DateTime? revokedAt);

  Device createdAt(DateTime? createdAt);

  Device endpointKind(NotificationEndpointKind? endpointKind);

  Device tokenClass(TokenClass? tokenClass);

  Device expiresAt(DateTime? expiresAt);

  Device reauthRequired(bool? reauthRequired);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Device(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Device(...).copyWith(id: 12, name: "My name")
  /// ````
  Device call({
    String? id,
    String? name,
    String? kind,
    String? version,
    DateTime? lastSeenAt,
    DateTime? revokedAt,
    DateTime? createdAt,
    NotificationEndpointKind? endpointKind,
    TokenClass? tokenClass,
    DateTime? expiresAt,
    bool? reauthRequired,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDevice.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDevice.copyWith.fieldName(...)`
class _$DeviceCWProxyImpl implements _$DeviceCWProxy {
  const _$DeviceCWProxyImpl(this._value);

  final Device _value;

  @override
  Device id(String? id) => this(id: id);

  @override
  Device name(String? name) => this(name: name);

  @override
  Device kind(String? kind) => this(kind: kind);

  @override
  Device version(String? version) => this(version: version);

  @override
  Device lastSeenAt(DateTime? lastSeenAt) => this(lastSeenAt: lastSeenAt);

  @override
  Device revokedAt(DateTime? revokedAt) => this(revokedAt: revokedAt);

  @override
  Device createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  Device endpointKind(NotificationEndpointKind? endpointKind) =>
      this(endpointKind: endpointKind);

  @override
  Device tokenClass(TokenClass? tokenClass) => this(tokenClass: tokenClass);

  @override
  Device expiresAt(DateTime? expiresAt) => this(expiresAt: expiresAt);

  @override
  Device reauthRequired(bool? reauthRequired) =>
      this(reauthRequired: reauthRequired);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Device(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Device(...).copyWith(id: 12, name: "My name")
  /// ````
  Device call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? lastSeenAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? endpointKind = const $CopyWithPlaceholder(),
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? reauthRequired = const $CopyWithPlaceholder(),
  }) {
    return Device(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String?,
      lastSeenAt: lastSeenAt == const $CopyWithPlaceholder()
          ? _value.lastSeenAt
          // ignore: cast_nullable_to_non_nullable
          : lastSeenAt as DateTime?,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
      endpointKind: endpointKind == const $CopyWithPlaceholder()
          ? _value.endpointKind
          // ignore: cast_nullable_to_non_nullable
          : endpointKind as NotificationEndpointKind?,
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
      reauthRequired: reauthRequired == const $CopyWithPlaceholder()
          ? _value.reauthRequired
          // ignore: cast_nullable_to_non_nullable
          : reauthRequired as bool?,
    );
  }
}

extension $DeviceCopyWith on Device {
  /// Returns a callable class that can be used as follows: `instanceOfDevice.copyWith(...)` or like so:`instanceOfDevice.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceCWProxy get copyWith => _$DeviceCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Device _$DeviceFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Device',
  json,
  ($checkedConvert) {
    final val = Device(
      id: $checkedConvert('id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      kind: $checkedConvert('kind', (v) => v as String?),
      version: $checkedConvert('version', (v) => v as String?),
      lastSeenAt: $checkedConvert(
        'last_seen_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      revokedAt: $checkedConvert(
        'revoked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      endpointKind: $checkedConvert(
        'endpoint_kind',
        (v) => $enumDecodeNullable(_$NotificationEndpointKindEnumMap, v),
      ),
      tokenClass: $checkedConvert(
        'token_class',
        (v) => $enumDecodeNullable(_$TokenClassEnumMap, v),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      reauthRequired: $checkedConvert('reauth_required', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'lastSeenAt': 'last_seen_at',
    'revokedAt': 'revoked_at',
    'createdAt': 'created_at',
    'endpointKind': 'endpoint_kind',
    'tokenClass': 'token_class',
    'expiresAt': 'expires_at',
    'reauthRequired': 'reauth_required',
  },
);

Map<String, dynamic> _$DeviceToJson(Device instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'kind': ?instance.kind,
  'version': ?instance.version,
  'last_seen_at': ?instance.lastSeenAt?.toIso8601String(),
  'revoked_at': ?instance.revokedAt?.toIso8601String(),
  'created_at': ?instance.createdAt?.toIso8601String(),
  'endpoint_kind': ?_$NotificationEndpointKindEnumMap[instance.endpointKind],
  'token_class': ?_$TokenClassEnumMap[instance.tokenClass],
  'expires_at': ?instance.expiresAt?.toIso8601String(),
  'reauth_required': ?instance.reauthRequired,
};

const _$NotificationEndpointKindEnumMap = {
  NotificationEndpointKind.NotificationEndpointKindIos: 'ios',
  NotificationEndpointKind.NotificationEndpointKindMacos: 'macos',
  NotificationEndpointKind.NotificationEndpointKindWindows: 'windows',
  NotificationEndpointKind.NotificationEndpointKindAndroid: 'android',
  NotificationEndpointKind.NotificationEndpointKindWeb: 'web',
  NotificationEndpointKind.NotificationEndpointKindCompanion: 'companion',
};

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};
