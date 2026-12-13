//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/direct_message_status.dart';
import 'package:hugo_api/src/model/agent_endpoint.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'direct_message.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DirectMessage {
  /// Returns a new [DirectMessage] instance.
  DirectMessage({

    required  this.id,

     this.accountId,

    required  this.initiator,

    required  this.recipient,

    required  this.status,

     this.crossAccount,

     this.messageCount,

     this.hop,

     this.lastMessageAt,

     this.closedAt,

     this.createdAt,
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
    
    name: r'initiator',
    required: true,
    includeIfNull: false,
  )


  final AgentEndpoint initiator;



  @JsonKey(
    
    name: r'recipient',
    required: true,
    includeIfNull: false,
  )


  final AgentEndpoint recipient;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final DirectMessageStatus status;



  @JsonKey(
    
    name: r'cross_account',
    required: false,
    includeIfNull: false,
  )


  final bool? crossAccount;



  @JsonKey(
    
    name: r'message_count',
    required: false,
    includeIfNull: false,
  )


  final int? messageCount;



      /// Bot-to-bot hop counter; a person's message resets it to 0.
  @JsonKey(
    
    name: r'hop',
    required: false,
    includeIfNull: false,
  )


  final int? hop;



  @JsonKey(
    
    name: r'last_message_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastMessageAt;



  @JsonKey(
    
    name: r'closed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? closedAt;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DirectMessage &&
      other.id == id &&
      other.accountId == accountId &&
      other.initiator == initiator &&
      other.recipient == recipient &&
      other.status == status &&
      other.crossAccount == crossAccount &&
      other.messageCount == messageCount &&
      other.hop == hop &&
      other.lastMessageAt == lastMessageAt &&
      other.closedAt == closedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        initiator.hashCode +
        recipient.hashCode +
        status.hashCode +
        crossAccount.hashCode +
        messageCount.hashCode +
        hop.hashCode +
        lastMessageAt.hashCode +
        closedAt.hashCode +
        createdAt.hashCode;

  factory DirectMessage.fromJson(Map<String, dynamic> json) => _$DirectMessageFromJson(json);

  Map<String, dynamic> toJson() => _$DirectMessageToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

