//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/peer_grant.dart';
import 'package:hugo_api/src/model/peer_inbound_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_peer_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotPeerPolicy {
  /// Returns a new [BotPeerPolicy] instance.
  BotPeerPolicy({

    required  this.botId,

    required  this.inboundMode,

     this.maxInboundPerHour,

     this.grants,

     this.version,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



  @JsonKey(
    
    name: r'inbound_mode',
    required: true,
    includeIfNull: false,
  )


  final PeerInboundMode inboundMode;



  @JsonKey(
    
    name: r'max_inbound_per_hour',
    required: false,
    includeIfNull: false,
  )


  final int? maxInboundPerHour;



  @JsonKey(
    
    name: r'grants',
    required: false,
    includeIfNull: false,
  )


  final List<PeerGrant>? grants;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotPeerPolicy &&
      other.botId == botId &&
      other.inboundMode == inboundMode &&
      other.maxInboundPerHour == maxInboundPerHour &&
      other.grants == grants &&
      other.version == version &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        botId.hashCode +
        inboundMode.hashCode +
        maxInboundPerHour.hashCode +
        grants.hashCode +
        version.hashCode +
        updatedAt.hashCode;

  factory BotPeerPolicy.fromJson(Map<String, dynamic> json) => _$BotPeerPolicyFromJson(json);

  Map<String, dynamic> toJson() => _$BotPeerPolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

