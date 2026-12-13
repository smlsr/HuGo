//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/peer_grant_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'peer_grant.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PeerGrant {
  /// Returns a new [PeerGrant] instance.
  PeerGrant({

    required  this.id,

    required  this.targetBotId,

    required  this.peerAddress,

     this.peerKind,

     this.peerId,

     this.peerAccountId,

    required  this.status,

    required  this.scope,

     this.dmId,

     this.decidedBy,

     this.decidedAt,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'target_bot_id',
    required: true,
    includeIfNull: false,
  )


  final String targetBotId;



  @JsonKey(
    
    name: r'peer_address',
    required: true,
    includeIfNull: false,
  )


  final String peerAddress;



      /// Peer kind.
  @JsonKey(
    
    name: r'peer_kind',
    required: false,
    includeIfNull: false,
  )


  final PeerGrantPeerKindEnum? peerKind;



  @JsonKey(
    
    name: r'peer_id',
    required: false,
    includeIfNull: false,
  )


  final String? peerId;



  @JsonKey(
    
    name: r'peer_account_id',
    required: false,
    includeIfNull: false,
  )


  final String? peerAccountId;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PeerGrantStatus status;



      /// Grant scope.
  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final PeerGrantScopeEnum scope;



  @JsonKey(
    
    name: r'dm_id',
    required: false,
    includeIfNull: false,
  )


  final String? dmId;



  @JsonKey(
    
    name: r'decided_by',
    required: false,
    includeIfNull: false,
  )


  final String? decidedBy;



  @JsonKey(
    
    name: r'decided_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? decidedAt;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PeerGrant &&
      other.id == id &&
      other.targetBotId == targetBotId &&
      other.peerAddress == peerAddress &&
      other.peerKind == peerKind &&
      other.peerId == peerId &&
      other.peerAccountId == peerAccountId &&
      other.status == status &&
      other.scope == scope &&
      other.dmId == dmId &&
      other.decidedBy == decidedBy &&
      other.decidedAt == decidedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        targetBotId.hashCode +
        peerAddress.hashCode +
        peerKind.hashCode +
        peerId.hashCode +
        peerAccountId.hashCode +
        status.hashCode +
        scope.hashCode +
        dmId.hashCode +
        decidedBy.hashCode +
        decidedAt.hashCode +
        createdAt.hashCode;

  factory PeerGrant.fromJson(Map<String, dynamic> json) => _$PeerGrantFromJson(json);

  Map<String, dynamic> toJson() => _$PeerGrantToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Peer kind.
enum PeerGrantPeerKindEnum {
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'task')
task(r'task');

const PeerGrantPeerKindEnum(this.value);

final String value;

@override
String toString() => value;
}


/// Grant scope.
enum PeerGrantScopeEnum {
@JsonValue(r'always')
always(r'always'),
@JsonValue(r'conversation')
conversation(r'conversation');

const PeerGrantScopeEnum(this.value);

final String value;

@override
String toString() => value;
}


