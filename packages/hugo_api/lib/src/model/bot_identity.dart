//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/peer_inbound_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_identity.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotIdentity {
  /// Returns a new [BotIdentity] instance.
  BotIdentity({

    required  this.botId,

    required  this.handle,

    required  this.address,

     this.canonical,

     this.peerCard,

     this.timezone,

     this.ownerUserId,

     this.peerInboundMode,

     this.version,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



  @JsonKey(
    
    name: r'handle',
    required: true,
    includeIfNull: false,
  )


  final String handle;



  @JsonKey(
    
    name: r'address',
    required: true,
    includeIfNull: false,
  )


  final String address;



      /// `hugo:<account-slug>/bot/<handle>`.
  @JsonKey(
    
    name: r'canonical',
    required: false,
    includeIfNull: false,
  )


  final String? canonical;



  @JsonKey(
    
    name: r'peer_card',
    required: false,
    includeIfNull: false,
  )


  final String? peerCard;



  @JsonKey(
    
    name: r'timezone',
    required: false,
    includeIfNull: false,
  )


  final String? timezone;



  @JsonKey(
    
    name: r'owner_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? ownerUserId;



  @JsonKey(
    
    name: r'peer_inbound_mode',
    required: false,
    includeIfNull: false,
  )


  final PeerInboundMode? peerInboundMode;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotIdentity &&
      other.botId == botId &&
      other.handle == handle &&
      other.address == address &&
      other.canonical == canonical &&
      other.peerCard == peerCard &&
      other.timezone == timezone &&
      other.ownerUserId == ownerUserId &&
      other.peerInboundMode == peerInboundMode &&
      other.version == version;

    @override
    int get hashCode =>
        botId.hashCode +
        handle.hashCode +
        address.hashCode +
        canonical.hashCode +
        peerCard.hashCode +
        timezone.hashCode +
        ownerUserId.hashCode +
        peerInboundMode.hashCode +
        version.hashCode;

  factory BotIdentity.fromJson(Map<String, dynamic> json) => _$BotIdentityFromJson(json);

  Map<String, dynamic> toJson() => _$BotIdentityToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

