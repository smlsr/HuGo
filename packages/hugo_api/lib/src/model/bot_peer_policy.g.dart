// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_peer_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotPeerPolicyCWProxy {
  BotPeerPolicy botId(String botId);

  BotPeerPolicy inboundMode(PeerInboundMode inboundMode);

  BotPeerPolicy maxInboundPerHour(int? maxInboundPerHour);

  BotPeerPolicy grants(List<PeerGrant>? grants);

  BotPeerPolicy version(int? version);

  BotPeerPolicy updatedAt(DateTime? updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotPeerPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotPeerPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  BotPeerPolicy call({
    String botId,
    PeerInboundMode inboundMode,
    int? maxInboundPerHour,
    List<PeerGrant>? grants,
    int? version,
    DateTime? updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotPeerPolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotPeerPolicy.copyWith.fieldName(...)`
class _$BotPeerPolicyCWProxyImpl implements _$BotPeerPolicyCWProxy {
  const _$BotPeerPolicyCWProxyImpl(this._value);

  final BotPeerPolicy _value;

  @override
  BotPeerPolicy botId(String botId) => this(botId: botId);

  @override
  BotPeerPolicy inboundMode(PeerInboundMode inboundMode) =>
      this(inboundMode: inboundMode);

  @override
  BotPeerPolicy maxInboundPerHour(int? maxInboundPerHour) =>
      this(maxInboundPerHour: maxInboundPerHour);

  @override
  BotPeerPolicy grants(List<PeerGrant>? grants) => this(grants: grants);

  @override
  BotPeerPolicy version(int? version) => this(version: version);

  @override
  BotPeerPolicy updatedAt(DateTime? updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotPeerPolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotPeerPolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  BotPeerPolicy call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? inboundMode = const $CopyWithPlaceholder(),
    Object? maxInboundPerHour = const $CopyWithPlaceholder(),
    Object? grants = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return BotPeerPolicy(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      inboundMode: inboundMode == const $CopyWithPlaceholder()
          ? _value.inboundMode
          // ignore: cast_nullable_to_non_nullable
          : inboundMode as PeerInboundMode,
      maxInboundPerHour: maxInboundPerHour == const $CopyWithPlaceholder()
          ? _value.maxInboundPerHour
          // ignore: cast_nullable_to_non_nullable
          : maxInboundPerHour as int?,
      grants: grants == const $CopyWithPlaceholder()
          ? _value.grants
          // ignore: cast_nullable_to_non_nullable
          : grants as List<PeerGrant>?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
    );
  }
}

extension $BotPeerPolicyCopyWith on BotPeerPolicy {
  /// Returns a callable class that can be used as follows: `instanceOfBotPeerPolicy.copyWith(...)` or like so:`instanceOfBotPeerPolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotPeerPolicyCWProxy get copyWith => _$BotPeerPolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotPeerPolicy _$BotPeerPolicyFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BotPeerPolicy',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['bot_id', 'inbound_mode']);
        final val = BotPeerPolicy(
          botId: $checkedConvert('bot_id', (v) => v as String),
          inboundMode: $checkedConvert(
            'inbound_mode',
            (v) => $enumDecode(_$PeerInboundModeEnumMap, v),
          ),
          maxInboundPerHour: $checkedConvert(
            'max_inbound_per_hour',
            (v) => (v as num?)?.toInt(),
          ),
          grants: $checkedConvert(
            'grants',
            (v) => (v as List<dynamic>?)
                ?.map((e) => PeerGrant.fromJson(e as Map<String, dynamic>))
                .toList(),
          ),
          version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'inboundMode': 'inbound_mode',
        'maxInboundPerHour': 'max_inbound_per_hour',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$BotPeerPolicyToJson(BotPeerPolicy instance) =>
    <String, dynamic>{
      'bot_id': instance.botId,
      'inbound_mode': _$PeerInboundModeEnumMap[instance.inboundMode]!,
      'max_inbound_per_hour': ?instance.maxInboundPerHour,
      'grants': ?instance.grants?.map((e) => e.toJson()).toList(),
      'version': ?instance.version,
      'updated_at': ?instance.updatedAt?.toIso8601String(),
    };

const _$PeerInboundModeEnumMap = {
  PeerInboundMode.allowAll: 'allow_all',
  PeerInboundMode.approveRequests: 'approve_requests',
  PeerInboundMode.denyAll: 'deny_all',
};
