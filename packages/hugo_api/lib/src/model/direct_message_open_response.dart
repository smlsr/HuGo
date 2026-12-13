//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/direct_message.dart';
import 'package:hugo_api/src/model/direct_message_entry.dart';
import 'package:hugo_api/src/model/peer_delivery.dart';
import 'package:hugo_api/src/model/peer_request.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'direct_message_open_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DirectMessageOpenResponse {
  /// Returns a new [DirectMessageOpenResponse] instance.
  DirectMessageOpenResponse({

    required  this.dm,

    required  this.delivery,

     this.message,

     this.peerRequest,
  });

  @JsonKey(
    
    name: r'dm',
    required: true,
    includeIfNull: false,
  )


  final DirectMessage dm;



  @JsonKey(
    
    name: r'delivery',
    required: true,
    includeIfNull: false,
  )


  final PeerDelivery delivery;



  @JsonKey(
    
    name: r'message',
    required: false,
    includeIfNull: false,
  )


  final DirectMessageEntry? message;



  @JsonKey(
    
    name: r'peer_request',
    required: false,
    includeIfNull: false,
  )


  final PeerRequest? peerRequest;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DirectMessageOpenResponse &&
      other.dm == dm &&
      other.delivery == delivery &&
      other.message == message &&
      other.peerRequest == peerRequest;

    @override
    int get hashCode =>
        dm.hashCode +
        delivery.hashCode +
        message.hashCode +
        peerRequest.hashCode;

  factory DirectMessageOpenResponse.fromJson(Map<String, dynamic> json) => _$DirectMessageOpenResponseFromJson(json);

  Map<String, dynamic> toJson() => _$DirectMessageOpenResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

