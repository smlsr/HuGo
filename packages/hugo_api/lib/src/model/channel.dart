//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/channel_member.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'channel.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Channel {
  /// Returns a new [Channel] instance.
  Channel({

     this.id,

     this.name,

     this.instructions,

     this.leadBotId,

     this.routing,

     this.version,

     this.conversationId,

     this.members,

     this.queued,

     this.commandCseq,

     this.messageId,

     this.runId,
  });

      /// Channel ULID.
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Human-readable channel name.
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Optional channel-wide instructions shared by member bots.
  @JsonKey(
    
    name: r'instructions',
    required: false,
    includeIfNull: false,
  )


  final String? instructions;



      /// Lead bot ULID used when `routing` is `lead`.
  @JsonKey(
    
    name: r'lead_bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? leadBotId;



      /// Message routing mode (`lead` or `auto`).
  @JsonKey(
    
    name: r'routing',
    required: false,
    includeIfNull: false,
  )


  final String? routing;



      /// Monotonic optimistic-concurrency config version starting at 1.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



      /// ULID of the channel's backing conversation, when created.
  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



      /// Current channel members (`bot` and `user`), when included.
  @JsonKey(
    
    name: r'members',
    required: false,
    includeIfNull: false,
  )


  final List<ChannelMember>? members;



      /// True when a mutation or channel message was durably queued as a cloud-to-bot command while the target bot device was offline.
  @JsonKey(
    
    name: r'queued',
    required: false,
    includeIfNull: false,
  )


  final bool? queued;



      /// Monotonic per-device command sequence number assigned when a command was enqueued.
  @JsonKey(
    
    name: r'command_cseq',
    required: false,
    includeIfNull: false,
  )


  final int? commandCseq;



      /// ULID of the persisted channel message returned by sendChannelMessage.
  @JsonKey(
    
    name: r'message_id',
    required: false,
    includeIfNull: false,
  )


  final String? messageId;



      /// ULID of the triggered bot run when a channel message was forwarded live.
  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Channel &&
      other.id == id &&
      other.name == name &&
      other.instructions == instructions &&
      other.leadBotId == leadBotId &&
      other.routing == routing &&
      other.version == version &&
      other.conversationId == conversationId &&
      other.members == members &&
      other.queued == queued &&
      other.commandCseq == commandCseq &&
      other.messageId == messageId &&
      other.runId == runId;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        instructions.hashCode +
        leadBotId.hashCode +
        routing.hashCode +
        version.hashCode +
        conversationId.hashCode +
        members.hashCode +
        queued.hashCode +
        commandCseq.hashCode +
        messageId.hashCode +
        runId.hashCode;

  factory Channel.fromJson(Map<String, dynamic> json) => _$ChannelFromJson(json);

  Map<String, dynamic> toJson() => _$ChannelToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

