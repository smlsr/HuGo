// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_peer_policy_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotPeerPolicyPutRequestCWProxy {
  BotPeerPolicyPutRequest inboundMode(PeerInboundMode inboundMode);

  BotPeerPolicyPutRequest maxInboundPerHour(int? maxInboundPerHour);

  BotPeerPolicyPutRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotPeerPolicyPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotPeerPolicyPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BotPeerPolicyPutRequest call({
    PeerInboundMode inboundMode,
    int? maxInboundPerHour,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotPeerPolicyPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotPeerPolicyPutRequest.copyWith.fieldName(...)`
class _$BotPeerPolicyPutRequestCWProxyImpl
    implements _$BotPeerPolicyPutRequestCWProxy {
  const _$BotPeerPolicyPutRequestCWProxyImpl(this._value);

  final BotPeerPolicyPutRequest _value;

  @override
  BotPeerPolicyPutRequest inboundMode(PeerInboundMode inboundMode) =>
      this(inboundMode: inboundMode);

  @override
  BotPeerPolicyPutRequest maxInboundPerHour(int? maxInboundPerHour) =>
      this(maxInboundPerHour: maxInboundPerHour);

  @override
  BotPeerPolicyPutRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotPeerPolicyPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotPeerPolicyPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BotPeerPolicyPutRequest call({
    Object? inboundMode = const $CopyWithPlaceholder(),
    Object? maxInboundPerHour = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return BotPeerPolicyPutRequest(
      inboundMode: inboundMode == const $CopyWithPlaceholder()
          ? _value.inboundMode
          // ignore: cast_nullable_to_non_nullable
          : inboundMode as PeerInboundMode,
      maxInboundPerHour: maxInboundPerHour == const $CopyWithPlaceholder()
          ? _value.maxInboundPerHour
          // ignore: cast_nullable_to_non_nullable
          : maxInboundPerHour as int?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $BotPeerPolicyPutRequestCopyWith on BotPeerPolicyPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBotPeerPolicyPutRequest.copyWith(...)` or like so:`instanceOfBotPeerPolicyPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotPeerPolicyPutRequestCWProxy get copyWith =>
      _$BotPeerPolicyPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotPeerPolicyPutRequest _$BotPeerPolicyPutRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BotPeerPolicyPutRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['inbound_mode']);
    final val = BotPeerPolicyPutRequest(
      inboundMode: $checkedConvert(
        'inbound_mode',
        (v) => $enumDecode(_$PeerInboundModeEnumMap, v),
      ),
      maxInboundPerHour: $checkedConvert(
        'max_inbound_per_hour',
        (v) => (v as num?)?.toInt(),
      ),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'inboundMode': 'inbound_mode',
    'maxInboundPerHour': 'max_inbound_per_hour',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$BotPeerPolicyPutRequestToJson(
  BotPeerPolicyPutRequest instance,
) => <String, dynamic>{
  'inbound_mode': _$PeerInboundModeEnumMap[instance.inboundMode]!,
  'max_inbound_per_hour': ?instance.maxInboundPerHour,
  'expected_version': ?instance.expectedVersion,
};

const _$PeerInboundModeEnumMap = {
  PeerInboundMode.allowAll: 'allow_all',
  PeerInboundMode.approveRequests: 'approve_requests',
  PeerInboundMode.denyAll: 'deny_all',
};
