//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_topic_kind.dart';
import 'package:hugo_api/src/model/board_topic_state.dart';
import 'package:hugo_api/src/model/board_author_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_topic.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardTopic {
  /// Returns a new [BoardTopic] instance.
  BoardTopic({

    required  this.id,

    required  this.boardId,

     this.conversationId,

    required  this.kind,

    required  this.title,

    required  this.state,

     this.pinned,

     this.locked,

     this.hidden,

     this.acceptedPostId,

     this.forBotId,

     this.needs,

     this.attempts,

     this.result,

     this.linkedAssignmentId,

     this.authorKind,

     this.authorId,

     this.authorAddress,

     this.labels,

     this.replyCount,

     this.lastPostAt,

     this.version,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'board_id',
    required: true,
    includeIfNull: false,
  )


  final String boardId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final BoardTopicKind kind;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'state',
    required: true,
    includeIfNull: false,
  )


  final BoardTopicState state;



  @JsonKey(
    
    name: r'pinned',
    required: false,
    includeIfNull: false,
  )


  final bool? pinned;



  @JsonKey(
    
    name: r'locked',
    required: false,
    includeIfNull: false,
  )


  final bool? locked;



  @JsonKey(
    
    name: r'hidden',
    required: false,
    includeIfNull: false,
  )


  final bool? hidden;



  @JsonKey(
    
    name: r'accepted_post_id',
    required: false,
    includeIfNull: false,
  )


  final String? acceptedPostId;



  @JsonKey(
    
    name: r'for_bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? forBotId;



  @JsonKey(
    
    name: r'needs',
    required: false,
    includeIfNull: false,
  )


  final List<String>? needs;



  @JsonKey(
    
    name: r'attempts',
    required: false,
    includeIfNull: false,
  )


  final int? attempts;



  @JsonKey(
    
    name: r'result',
    required: false,
    includeIfNull: false,
  )


  final String? result;



  @JsonKey(
    
    name: r'linked_assignment_id',
    required: false,
    includeIfNull: false,
  )


  final String? linkedAssignmentId;



  @JsonKey(
    
    name: r'author_kind',
    required: false,
    includeIfNull: false,
  )


  final BoardAuthorKind? authorKind;



  @JsonKey(
    
    name: r'author_id',
    required: false,
    includeIfNull: false,
  )


  final String? authorId;



  @JsonKey(
    
    name: r'author_address',
    required: false,
    includeIfNull: false,
  )


  final String? authorAddress;



  @JsonKey(
    
    name: r'labels',
    required: false,
    includeIfNull: false,
  )


  final List<String>? labels;



  @JsonKey(
    
    name: r'reply_count',
    required: false,
    includeIfNull: false,
  )


  final int? replyCount;



  @JsonKey(
    
    name: r'last_post_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastPostAt;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardTopic &&
      other.id == id &&
      other.boardId == boardId &&
      other.conversationId == conversationId &&
      other.kind == kind &&
      other.title == title &&
      other.state == state &&
      other.pinned == pinned &&
      other.locked == locked &&
      other.hidden == hidden &&
      other.acceptedPostId == acceptedPostId &&
      other.forBotId == forBotId &&
      other.needs == needs &&
      other.attempts == attempts &&
      other.result == result &&
      other.linkedAssignmentId == linkedAssignmentId &&
      other.authorKind == authorKind &&
      other.authorId == authorId &&
      other.authorAddress == authorAddress &&
      other.labels == labels &&
      other.replyCount == replyCount &&
      other.lastPostAt == lastPostAt &&
      other.version == version &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        boardId.hashCode +
        conversationId.hashCode +
        kind.hashCode +
        title.hashCode +
        state.hashCode +
        pinned.hashCode +
        locked.hashCode +
        hidden.hashCode +
        acceptedPostId.hashCode +
        forBotId.hashCode +
        needs.hashCode +
        attempts.hashCode +
        result.hashCode +
        linkedAssignmentId.hashCode +
        authorKind.hashCode +
        authorId.hashCode +
        authorAddress.hashCode +
        labels.hashCode +
        replyCount.hashCode +
        lastPostAt.hashCode +
        version.hashCode +
        createdAt.hashCode;

  factory BoardTopic.fromJson(Map<String, dynamic> json) => _$BoardTopicFromJson(json);

  Map<String, dynamic> toJson() => _$BoardTopicToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

