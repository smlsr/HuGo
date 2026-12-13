//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/peer_inbound_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_peer_policy_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotPeerPolicyPutRequest {
  /// Returns a new [BotPeerPolicyPutRequest] instance.
  BotPeerPolicyPutRequest({

    required  this.inboundMode,

     this.maxInboundPerHour,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'inbound_mode',
    required: true,
    includeIfNull: false,
  )


  final PeerInboundMode inboundMode;



          // minimum: 0
          // maximum: 1000
  @JsonKey(
    
    name: r'max_inbound_per_hour',
    required: false,
    includeIfNull: false,
  )


  final int? maxInboundPerHour;



  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotPeerPolicyPutRequest &&
      other.inboundMode == inboundMode &&
      other.maxInboundPerHour == maxInboundPerHour &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        inboundMode.hashCode +
        maxInboundPerHour.hashCode +
        expectedVersion.hashCode;

  factory BotPeerPolicyPutRequest.fromJson(Map<String, dynamic> json) => _$BotPeerPolicyPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BotPeerPolicyPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

