// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_open_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageOpenResponseCWProxy {
  DirectMessageOpenResponse dm(DirectMessage dm);

  DirectMessageOpenResponse delivery(PeerDelivery delivery);

  DirectMessageOpenResponse message(DirectMessageEntry? message);

  DirectMessageOpenResponse peerRequest(PeerRequest? peerRequest);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageOpenResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageOpenResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageOpenResponse call({
    DirectMessage dm,
    PeerDelivery delivery,
    DirectMessageEntry? message,
    PeerRequest? peerRequest,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageOpenResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageOpenResponse.copyWith.fieldName(...)`
class _$DirectMessageOpenResponseCWProxyImpl
    implements _$DirectMessageOpenResponseCWProxy {
  const _$DirectMessageOpenResponseCWProxyImpl(this._value);

  final DirectMessageOpenResponse _value;

  @override
  DirectMessageOpenResponse dm(DirectMessage dm) => this(dm: dm);

  @override
  DirectMessageOpenResponse delivery(PeerDelivery delivery) =>
      this(delivery: delivery);

  @override
  DirectMessageOpenResponse message(DirectMessageEntry? message) =>
      this(message: message);

  @override
  DirectMessageOpenResponse peerRequest(PeerRequest? peerRequest) =>
      this(peerRequest: peerRequest);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageOpenResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageOpenResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageOpenResponse call({
    Object? dm = const $CopyWithPlaceholder(),
    Object? delivery = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
    Object? peerRequest = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageOpenResponse(
      dm: dm == const $CopyWithPlaceholder()
          ? _value.dm
          // ignore: cast_nullable_to_non_nullable
          : dm as DirectMessage,
      delivery: delivery == const $CopyWithPlaceholder()
          ? _value.delivery
          // ignore: cast_nullable_to_non_nullable
          : delivery as PeerDelivery,
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as DirectMessageEntry?,
      peerRequest: peerRequest == const $CopyWithPlaceholder()
          ? _value.peerRequest
          // ignore: cast_nullable_to_non_nullable
          : peerRequest as PeerRequest?,
    );
  }
}

extension $DirectMessageOpenResponseCopyWith on DirectMessageOpenResponse {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageOpenResponse.copyWith(...)` or like so:`instanceOfDirectMessageOpenResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageOpenResponseCWProxy get copyWith =>
      _$DirectMessageOpenResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageOpenResponse _$DirectMessageOpenResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DirectMessageOpenResponse',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['dm', 'delivery']);
    final val = DirectMessageOpenResponse(
      dm: $checkedConvert(
        'dm',
        (v) => DirectMessage.fromJson(v as Map<String, dynamic>),
      ),
      delivery: $checkedConvert(
        'delivery',
        (v) => $enumDecode(_$PeerDeliveryEnumMap, v),
      ),
      message: $checkedConvert(
        'message',
        (v) => v == null
            ? null
            : DirectMessageEntry.fromJson(v as Map<String, dynamic>),
      ),
      peerRequest: $checkedConvert(
        'peer_request',
        (v) =>
            v == null ? null : PeerRequest.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'peerRequest': 'peer_request'},
);

Map<String, dynamic> _$DirectMessageOpenResponseToJson(
  DirectMessageOpenResponse instance,
) => <String, dynamic>{
  'dm': instance.dm.toJson(),
  'delivery': _$PeerDeliveryEnumMap[instance.delivery]!,
  'message': ?instance.message?.toJson(),
  'peer_request': ?instance.peerRequest?.toJson(),
};

const _$PeerDeliveryEnumMap = {
  PeerDelivery.delivered: 'delivered',
  PeerDelivery.pendingApproval: 'pending_approval',
  PeerDelivery.held: 'held',
  PeerDelivery.refused: 'refused',
};
