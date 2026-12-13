//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/direct_message_entry.dart';
import 'package:hugo_api/src/model/peer_delivery.dart';
import 'package:hugo_api/src/model/peer_request.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'direct_message_send_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DirectMessageSendResponse {
  /// Returns a new [DirectMessageSendResponse] instance.
  DirectMessageSendResponse({

    required  this.message,

    required  this.delivery,

     this.peerRequest,
  });

  @JsonKey(
    
    name: r'message',
    required: true,
    includeIfNull: false,
  )


  final DirectMessageEntry message;



  @JsonKey(
    
    name: r'delivery',
    required: true,
    includeIfNull: false,
  )


  final PeerDelivery delivery;



  @JsonKey(
    
    name: r'peer_request',
    required: false,
    includeIfNull: false,
  )


  final PeerRequest? peerRequest;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DirectMessageSendResponse &&
      other.message == message &&
      other.delivery == delivery &&
      other.peerRequest == peerRequest;

    @override
    int get hashCode =>
        message.hashCode +
        delivery.hashCode +
        peerRequest.hashCode;

  factory DirectMessageSendResponse.fromJson(Map<String, dynamic> json) => _$DirectMessageSendResponseFromJson(json);

  Map<String, dynamic> toJson() => _$DirectMessageSendResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

