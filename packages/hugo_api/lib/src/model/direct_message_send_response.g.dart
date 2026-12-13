// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_send_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageSendResponseCWProxy {
  DirectMessageSendResponse message(DirectMessageEntry message);

  DirectMessageSendResponse delivery(PeerDelivery delivery);

  DirectMessageSendResponse peerRequest(PeerRequest? peerRequest);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageSendResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageSendResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageSendResponse call({
    DirectMessageEntry message,
    PeerDelivery delivery,
    PeerRequest? peerRequest,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageSendResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageSendResponse.copyWith.fieldName(...)`
class _$DirectMessageSendResponseCWProxyImpl
    implements _$DirectMessageSendResponseCWProxy {
  const _$DirectMessageSendResponseCWProxyImpl(this._value);

  final DirectMessageSendResponse _value;

  @override
  DirectMessageSendResponse message(DirectMessageEntry message) =>
      this(message: message);

  @override
  DirectMessageSendResponse delivery(PeerDelivery delivery) =>
      this(delivery: delivery);

  @override
  DirectMessageSendResponse peerRequest(PeerRequest? peerRequest) =>
      this(peerRequest: peerRequest);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageSendResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageSendResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageSendResponse call({
    Object? message = const $CopyWithPlaceholder(),
    Object? delivery = const $CopyWithPlaceholder(),
    Object? peerRequest = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageSendResponse(
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as DirectMessageEntry,
      delivery: delivery == const $CopyWithPlaceholder()
          ? _value.delivery
          // ignore: cast_nullable_to_non_nullable
          : delivery as PeerDelivery,
      peerRequest: peerRequest == const $CopyWithPlaceholder()
          ? _value.peerRequest
          // ignore: cast_nullable_to_non_nullable
          : peerRequest as PeerRequest?,
    );
  }
}

extension $DirectMessageSendResponseCopyWith on DirectMessageSendResponse {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageSendResponse.copyWith(...)` or like so:`instanceOfDirectMessageSendResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageSendResponseCWProxy get copyWith =>
      _$DirectMessageSendResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageSendResponse _$DirectMessageSendResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DirectMessageSendResponse',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['message', 'delivery']);
    final val = DirectMessageSendResponse(
      message: $checkedConvert(
        'message',
        (v) => DirectMessageEntry.fromJson(v as Map<String, dynamic>),
      ),
      delivery: $checkedConvert(
        'delivery',
        (v) => $enumDecode(_$PeerDeliveryEnumMap, v),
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

Map<String, dynamic> _$DirectMessageSendResponseToJson(
  DirectMessageSendResponse instance,
) => <String, dynamic>{
  'message': instance.message.toJson(),
  'delivery': _$PeerDeliveryEnumMap[instance.delivery]!,
  'peer_request': ?instance.peerRequest?.toJson(),
};

const _$PeerDeliveryEnumMap = {
  PeerDelivery.delivered: 'delivered',
  PeerDelivery.pendingApproval: 'pending_approval',
  PeerDelivery.held: 'held',
  PeerDelivery.refused: 'refused',
};
