//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/peer_delivery.dart';
import 'package:hugo_api/src/model/direct_message_reply.dart';
import 'package:hugo_api/src/model/artifact_ref.dart';
import 'package:hugo_api/src/model/direct_message_intent.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'direct_message_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DirectMessageEntry {
  /// Returns a new [DirectMessageEntry] instance.
  DirectMessageEntry({

    required  this.id,

    required  this.dmId,

    required  this.fromAddress,

     this.intent,

     this.text,

     this.data,

     this.artifactRefs,

     this.reply,

     this.hop,

     this.tainted,

    required  this.delivery,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'dm_id',
    required: true,
    includeIfNull: false,
  )


  final String dmId;



  @JsonKey(
    
    name: r'from_address',
    required: true,
    includeIfNull: false,
  )


  final String fromAddress;



  @JsonKey(
    
    name: r'intent',
    required: false,
    includeIfNull: false,
  )


  final DirectMessageIntent? intent;



  @JsonKey(
    
    name: r'text',
    required: false,
    includeIfNull: false,
  )


  final String? text;



  @JsonKey(
    
    name: r'data',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? data;



  @JsonKey(
    
    name: r'artifact_refs',
    required: false,
    includeIfNull: false,
  )


  final List<ArtifactRef>? artifactRefs;



  @JsonKey(
    
    name: r'reply',
    required: false,
    includeIfNull: false,
  )


  final DirectMessageReply? reply;



  @JsonKey(
    
    name: r'hop',
    required: false,
    includeIfNull: false,
  )


  final int? hop;



  @JsonKey(
    
    name: r'tainted',
    required: false,
    includeIfNull: false,
  )


  final bool? tainted;



  @JsonKey(
    
    name: r'delivery',
    required: true,
    includeIfNull: false,
  )


  final PeerDelivery delivery;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DirectMessageEntry &&
      other.id == id &&
      other.dmId == dmId &&
      other.fromAddress == fromAddress &&
      other.intent == intent &&
      other.text == text &&
      other.data == data &&
      other.artifactRefs == artifactRefs &&
      other.reply == reply &&
      other.hop == hop &&
      other.tainted == tainted &&
      other.delivery == delivery &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        dmId.hashCode +
        fromAddress.hashCode +
        intent.hashCode +
        text.hashCode +
        data.hashCode +
        artifactRefs.hashCode +
        reply.hashCode +
        hop.hashCode +
        tainted.hashCode +
        delivery.hashCode +
        createdAt.hashCode;

  factory DirectMessageEntry.fromJson(Map<String, dynamic> json) => _$DirectMessageEntryFromJson(json);

  Map<String, dynamic> toJson() => _$DirectMessageEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

