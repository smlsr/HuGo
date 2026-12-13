//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/peer_request_status.dart';
import 'package:hugo_api/src/model/peer_request_decision.dart';
import 'package:hugo_api/src/model/direct_message_intent.dart';
import 'package:hugo_api/src/model/peer_request_channel.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'peer_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PeerRequest {
  /// Returns a new [PeerRequest] instance.
  PeerRequest({

    required  this.id,

     this.accountId,

     this.dmId,

     this.boardPostId,

     this.assignmentId,

    required  this.fromAddress,

     this.fromBotId,

     this.fromAccountId,

     this.toAddress,

    required  this.toBotId,

    required  this.channel,

     this.intent,

     this.preview,

    required  this.status,

     this.decision,

     this.requestVersion,

     this.approvalId,

     this.decidedBy,

     this.decidedAt,

     this.createdAt,

     this.expiresAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'dm_id',
    required: false,
    includeIfNull: false,
  )


  final String? dmId;



  @JsonKey(
    
    name: r'board_post_id',
    required: false,
    includeIfNull: false,
  )


  final String? boardPostId;



  @JsonKey(
    
    name: r'assignment_id',
    required: false,
    includeIfNull: false,
  )


  final String? assignmentId;



  @JsonKey(
    
    name: r'from_address',
    required: true,
    includeIfNull: false,
  )


  final String fromAddress;



  @JsonKey(
    
    name: r'from_bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? fromBotId;



  @JsonKey(
    
    name: r'from_account_id',
    required: false,
    includeIfNull: false,
  )


  final String? fromAccountId;



  @JsonKey(
    
    name: r'to_address',
    required: false,
    includeIfNull: false,
  )


  final String? toAddress;



  @JsonKey(
    
    name: r'to_bot_id',
    required: true,
    includeIfNull: false,
  )


  final String toBotId;



  @JsonKey(
    
    name: r'channel',
    required: true,
    includeIfNull: false,
  )


  final PeerRequestChannel channel;



  @JsonKey(
    
    name: r'intent',
    required: false,
    includeIfNull: false,
  )


  final DirectMessageIntent? intent;



      /// Redacted first 280 characters, rendered as untrusted text.
  @JsonKey(
    
    name: r'preview',
    required: false,
    includeIfNull: false,
  )


  final String? preview;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PeerRequestStatus status;



  @JsonKey(
    
    name: r'decision',
    required: false,
    includeIfNull: false,
  )


  final PeerRequestDecision? decision;



  @JsonKey(
    
    name: r'request_version',
    required: false,
    includeIfNull: false,
  )


  final int? requestVersion;



  @JsonKey(
    
    name: r'approval_id',
    required: false,
    includeIfNull: false,
  )


  final String? approvalId;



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



  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PeerRequest &&
      other.id == id &&
      other.accountId == accountId &&
      other.dmId == dmId &&
      other.boardPostId == boardPostId &&
      other.assignmentId == assignmentId &&
      other.fromAddress == fromAddress &&
      other.fromBotId == fromBotId &&
      other.fromAccountId == fromAccountId &&
      other.toAddress == toAddress &&
      other.toBotId == toBotId &&
      other.channel == channel &&
      other.intent == intent &&
      other.preview == preview &&
      other.status == status &&
      other.decision == decision &&
      other.requestVersion == requestVersion &&
      other.approvalId == approvalId &&
      other.decidedBy == decidedBy &&
      other.decidedAt == decidedAt &&
      other.createdAt == createdAt &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        dmId.hashCode +
        boardPostId.hashCode +
        assignmentId.hashCode +
        fromAddress.hashCode +
        fromBotId.hashCode +
        fromAccountId.hashCode +
        toAddress.hashCode +
        toBotId.hashCode +
        channel.hashCode +
        intent.hashCode +
        preview.hashCode +
        status.hashCode +
        decision.hashCode +
        requestVersion.hashCode +
        approvalId.hashCode +
        decidedBy.hashCode +
        decidedAt.hashCode +
        createdAt.hashCode +
        expiresAt.hashCode;

  factory PeerRequest.fromJson(Map<String, dynamic> json) => _$PeerRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PeerRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

