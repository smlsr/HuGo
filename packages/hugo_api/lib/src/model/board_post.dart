//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_post_delivery.dart';
import 'package:hugo_api/src/model/board_author_kind.dart';
import 'package:hugo_api/src/model/attachment.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_post.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardPost {
  /// Returns a new [BoardPost] instance.
  BoardPost({

    required  this.id,

    required  this.topicId,

     this.boardId,

     this.messageId,

     this.replyToPostId,

    required  this.authorKind,

    required  this.authorId,

     this.authorAccountId,

     this.authorAddress,

    required  this.body,

     this.data,

     this.mentions,

     this.attachments,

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
    
    name: r'topic_id',
    required: true,
    includeIfNull: false,
  )


  final String topicId;



  @JsonKey(
    
    name: r'board_id',
    required: false,
    includeIfNull: false,
  )


  final String? boardId;



  @JsonKey(
    
    name: r'message_id',
    required: false,
    includeIfNull: false,
  )


  final String? messageId;



  @JsonKey(
    
    name: r'reply_to_post_id',
    required: false,
    includeIfNull: false,
  )


  final String? replyToPostId;



  @JsonKey(
    
    name: r'author_kind',
    required: true,
    includeIfNull: false,
  )


  final BoardAuthorKind authorKind;



  @JsonKey(
    
    name: r'author_id',
    required: true,
    includeIfNull: false,
  )


  final String authorId;



  @JsonKey(
    
    name: r'author_account_id',
    required: false,
    includeIfNull: false,
  )


  final String? authorAccountId;



  @JsonKey(
    
    name: r'author_address',
    required: false,
    includeIfNull: false,
  )


  final String? authorAddress;



  @JsonKey(
    
    name: r'body',
    required: true,
    includeIfNull: false,
  )


  final String body;



  @JsonKey(
    
    name: r'data',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? data;



  @JsonKey(
    
    name: r'mentions',
    required: false,
    includeIfNull: false,
  )


  final List<String>? mentions;



  @JsonKey(
    
    name: r'attachments',
    required: false,
    includeIfNull: false,
  )


  final List<Attachment>? attachments;



      /// True for every post not authored by the reading bot's own person.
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


  final BoardPostDelivery delivery;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardPost &&
      other.id == id &&
      other.topicId == topicId &&
      other.boardId == boardId &&
      other.messageId == messageId &&
      other.replyToPostId == replyToPostId &&
      other.authorKind == authorKind &&
      other.authorId == authorId &&
      other.authorAccountId == authorAccountId &&
      other.authorAddress == authorAddress &&
      other.body == body &&
      other.data == data &&
      other.mentions == mentions &&
      other.attachments == attachments &&
      other.tainted == tainted &&
      other.delivery == delivery &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        topicId.hashCode +
        boardId.hashCode +
        messageId.hashCode +
        replyToPostId.hashCode +
        authorKind.hashCode +
        authorId.hashCode +
        authorAccountId.hashCode +
        authorAddress.hashCode +
        body.hashCode +
        data.hashCode +
        mentions.hashCode +
        attachments.hashCode +
        tainted.hashCode +
        delivery.hashCode +
        createdAt.hashCode;

  factory BoardPost.fromJson(Map<String, dynamic> json) => _$BoardPostFromJson(json);

  Map<String, dynamic> toJson() => _$BoardPostToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

