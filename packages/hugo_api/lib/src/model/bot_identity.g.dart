// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_identity.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotIdentityCWProxy {
  BotIdentity botId(String botId);

  BotIdentity handle(String handle);

  BotIdentity address(String address);

  BotIdentity canonical(String? canonical);

  BotIdentity peerCard(String? peerCard);

  BotIdentity timezone(String? timezone);

  BotIdentity ownerUserId(String? ownerUserId);

  BotIdentity peerInboundMode(PeerInboundMode? peerInboundMode);

  BotIdentity version(int? version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotIdentity(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotIdentity(...).copyWith(id: 12, name: "My name")
  /// ````
  BotIdentity call({
    String botId,
    String handle,
    String address,
    String? canonical,
    String? peerCard,
    String? timezone,
    String? ownerUserId,
    PeerInboundMode? peerInboundMode,
    int? version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotIdentity.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotIdentity.copyWith.fieldName(...)`
class _$BotIdentityCWProxyImpl implements _$BotIdentityCWProxy {
  const _$BotIdentityCWProxyImpl(this._value);

  final BotIdentity _value;

  @override
  BotIdentity botId(String botId) => this(botId: botId);

  @override
  BotIdentity handle(String handle) => this(handle: handle);

  @override
  BotIdentity address(String address) => this(address: address);

  @override
  BotIdentity canonical(String? canonical) => this(canonical: canonical);

  @override
  BotIdentity peerCard(String? peerCard) => this(peerCard: peerCard);

  @override
  BotIdentity timezone(String? timezone) => this(timezone: timezone);

  @override
  BotIdentity ownerUserId(String? ownerUserId) =>
      this(ownerUserId: ownerUserId);

  @override
  BotIdentity peerInboundMode(PeerInboundMode? peerInboundMode) =>
      this(peerInboundMode: peerInboundMode);

  @override
  BotIdentity version(int? version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotIdentity(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotIdentity(...).copyWith(id: 12, name: "My name")
  /// ````
  BotIdentity call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? handle = const $CopyWithPlaceholder(),
    Object? address = const $CopyWithPlaceholder(),
    Object? canonical = const $CopyWithPlaceholder(),
    Object? peerCard = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? ownerUserId = const $CopyWithPlaceholder(),
    Object? peerInboundMode = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return BotIdentity(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      handle: handle == const $CopyWithPlaceholder()
          ? _value.handle
          // ignore: cast_nullable_to_non_nullable
          : handle as String,
      address: address == const $CopyWithPlaceholder()
          ? _value.address
          // ignore: cast_nullable_to_non_nullable
          : address as String,
      canonical: canonical == const $CopyWithPlaceholder()
          ? _value.canonical
          // ignore: cast_nullable_to_non_nullable
          : canonical as String?,
      peerCard: peerCard == const $CopyWithPlaceholder()
          ? _value.peerCard
          // ignore: cast_nullable_to_non_nullable
          : peerCard as String?,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String?,
      ownerUserId: ownerUserId == const $CopyWithPlaceholder()
          ? _value.ownerUserId
          // ignore: cast_nullable_to_non_nullable
          : ownerUserId as String?,
      peerInboundMode: peerInboundMode == const $CopyWithPlaceholder()
          ? _value.peerInboundMode
          // ignore: cast_nullable_to_non_nullable
          : peerInboundMode as PeerInboundMode?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
    );
  }
}

extension $BotIdentityCopyWith on BotIdentity {
  /// Returns a callable class that can be used as follows: `instanceOfBotIdentity.copyWith(...)` or like so:`instanceOfBotIdentity.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotIdentityCWProxy get copyWith => _$BotIdentityCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotIdentity _$BotIdentityFromJson(Map<String, dynamic> json) => $checkedCreate(
  'BotIdentity',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['bot_id', 'handle', 'address']);
    final val = BotIdentity(
      botId: $checkedConvert('bot_id', (v) => v as String),
      handle: $checkedConvert('handle', (v) => v as String),
      address: $checkedConvert('address', (v) => v as String),
      canonical: $checkedConvert('canonical', (v) => v as String?),
      peerCard: $checkedConvert('peer_card', (v) => v as String?),
      timezone: $checkedConvert('timezone', (v) => v as String?),
      ownerUserId: $checkedConvert('owner_user_id', (v) => v as String?),
      peerInboundMode: $checkedConvert(
        'peer_inbound_mode',
        (v) => $enumDecodeNullable(_$PeerInboundModeEnumMap, v),
      ),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'peerCard': 'peer_card',
    'ownerUserId': 'owner_user_id',
    'peerInboundMode': 'peer_inbound_mode',
  },
);

Map<String, dynamic> _$BotIdentityToJson(BotIdentity instance) =>
    <String, dynamic>{
      'bot_id': instance.botId,
      'handle': instance.handle,
      'address': instance.address,
      'canonical': ?instance.canonical,
      'peer_card': ?instance.peerCard,
      'timezone': ?instance.timezone,
      'owner_user_id': ?instance.ownerUserId,
      'peer_inbound_mode': ?_$PeerInboundModeEnumMap[instance.peerInboundMode],
      'version': ?instance.version,
    };

const _$PeerInboundModeEnumMap = {
  PeerInboundMode.allowAll: 'allow_all',
  PeerInboundMode.approveRequests: 'approve_requests',
  PeerInboundMode.denyAll: 'deny_all',
};
