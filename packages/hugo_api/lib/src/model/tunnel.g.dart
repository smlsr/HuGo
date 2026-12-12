// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'tunnel.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TunnelCWProxy {
  Tunnel sessionId(String? sessionId);

  Tunnel deviceId(String? deviceId);

  Tunnel protocol(String? protocol);

  Tunnel version(String? version);

  Tunnel platform(String? platform);

  Tunnel botIds(List<String>? botIds);

  Tunnel replica(String? replica);

  Tunnel maxStreams(int? maxStreams);

  Tunnel maxBodyBytes(int? maxBodyBytes);

  Tunnel keepaliveSeconds(int? keepaliveSeconds);

  Tunnel connectedAt(DateTime? connectedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Tunnel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Tunnel(...).copyWith(id: 12, name: "My name")
  /// ````
  Tunnel call({
    String? sessionId,
    String? deviceId,
    String? protocol,
    String? version,
    String? platform,
    List<String>? botIds,
    String? replica,
    int? maxStreams,
    int? maxBodyBytes,
    int? keepaliveSeconds,
    DateTime? connectedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTunnel.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTunnel.copyWith.fieldName(...)`
class _$TunnelCWProxyImpl implements _$TunnelCWProxy {
  const _$TunnelCWProxyImpl(this._value);

  final Tunnel _value;

  @override
  Tunnel sessionId(String? sessionId) => this(sessionId: sessionId);

  @override
  Tunnel deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  Tunnel protocol(String? protocol) => this(protocol: protocol);

  @override
  Tunnel version(String? version) => this(version: version);

  @override
  Tunnel platform(String? platform) => this(platform: platform);

  @override
  Tunnel botIds(List<String>? botIds) => this(botIds: botIds);

  @override
  Tunnel replica(String? replica) => this(replica: replica);

  @override
  Tunnel maxStreams(int? maxStreams) => this(maxStreams: maxStreams);

  @override
  Tunnel maxBodyBytes(int? maxBodyBytes) => this(maxBodyBytes: maxBodyBytes);

  @override
  Tunnel keepaliveSeconds(int? keepaliveSeconds) =>
      this(keepaliveSeconds: keepaliveSeconds);

  @override
  Tunnel connectedAt(DateTime? connectedAt) => this(connectedAt: connectedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Tunnel(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Tunnel(...).copyWith(id: 12, name: "My name")
  /// ````
  Tunnel call({
    Object? sessionId = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? protocol = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? platform = const $CopyWithPlaceholder(),
    Object? botIds = const $CopyWithPlaceholder(),
    Object? replica = const $CopyWithPlaceholder(),
    Object? maxStreams = const $CopyWithPlaceholder(),
    Object? maxBodyBytes = const $CopyWithPlaceholder(),
    Object? keepaliveSeconds = const $CopyWithPlaceholder(),
    Object? connectedAt = const $CopyWithPlaceholder(),
  }) {
    return Tunnel(
      sessionId: sessionId == const $CopyWithPlaceholder()
          ? _value.sessionId
          // ignore: cast_nullable_to_non_nullable
          : sessionId as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      protocol: protocol == const $CopyWithPlaceholder()
          ? _value.protocol
          // ignore: cast_nullable_to_non_nullable
          : protocol as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String?,
      platform: platform == const $CopyWithPlaceholder()
          ? _value.platform
          // ignore: cast_nullable_to_non_nullable
          : platform as String?,
      botIds: botIds == const $CopyWithPlaceholder()
          ? _value.botIds
          // ignore: cast_nullable_to_non_nullable
          : botIds as List<String>?,
      replica: replica == const $CopyWithPlaceholder()
          ? _value.replica
          // ignore: cast_nullable_to_non_nullable
          : replica as String?,
      maxStreams: maxStreams == const $CopyWithPlaceholder()
          ? _value.maxStreams
          // ignore: cast_nullable_to_non_nullable
          : maxStreams as int?,
      maxBodyBytes: maxBodyBytes == const $CopyWithPlaceholder()
          ? _value.maxBodyBytes
          // ignore: cast_nullable_to_non_nullable
          : maxBodyBytes as int?,
      keepaliveSeconds: keepaliveSeconds == const $CopyWithPlaceholder()
          ? _value.keepaliveSeconds
          // ignore: cast_nullable_to_non_nullable
          : keepaliveSeconds as int?,
      connectedAt: connectedAt == const $CopyWithPlaceholder()
          ? _value.connectedAt
          // ignore: cast_nullable_to_non_nullable
          : connectedAt as DateTime?,
    );
  }
}

extension $TunnelCopyWith on Tunnel {
  /// Returns a callable class that can be used as follows: `instanceOfTunnel.copyWith(...)` or like so:`instanceOfTunnel.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TunnelCWProxy get copyWith => _$TunnelCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Tunnel _$TunnelFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Tunnel',
  json,
  ($checkedConvert) {
    final val = Tunnel(
      sessionId: $checkedConvert('session_id', (v) => v as String?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      protocol: $checkedConvert('protocol', (v) => v as String?),
      version: $checkedConvert('version', (v) => v as String?),
      platform: $checkedConvert('platform', (v) => v as String?),
      botIds: $checkedConvert(
        'bot_ids',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      replica: $checkedConvert('replica', (v) => v as String?),
      maxStreams: $checkedConvert('max_streams', (v) => (v as num?)?.toInt()),
      maxBodyBytes: $checkedConvert(
        'max_body_bytes',
        (v) => (v as num?)?.toInt(),
      ),
      keepaliveSeconds: $checkedConvert(
        'keepalive_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      connectedAt: $checkedConvert(
        'connected_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'sessionId': 'session_id',
    'deviceId': 'device_id',
    'botIds': 'bot_ids',
    'maxStreams': 'max_streams',
    'maxBodyBytes': 'max_body_bytes',
    'keepaliveSeconds': 'keepalive_seconds',
    'connectedAt': 'connected_at',
  },
);

Map<String, dynamic> _$TunnelToJson(Tunnel instance) => <String, dynamic>{
  'session_id': ?instance.sessionId,
  'device_id': ?instance.deviceId,
  'protocol': ?instance.protocol,
  'version': ?instance.version,
  'platform': ?instance.platform,
  'bot_ids': ?instance.botIds,
  'replica': ?instance.replica,
  'max_streams': ?instance.maxStreams,
  'max_body_bytes': ?instance.maxBodyBytes,
  'keepalive_seconds': ?instance.keepaliveSeconds,
  'connected_at': ?instance.connectedAt?.toIso8601String(),
};
