//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_topic_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_topic_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardTopicCreateRequest {
  /// Returns a new [BoardTopicCreateRequest] instance.
  BoardTopicCreateRequest({

    required  this.kind,

    required  this.title,

    required  this.body,

     this.labels,

     this.mentions,

     this.attachmentIds,

     this.data,

     this.forBotId,

     this.needs,

     this.asBotId,
  });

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
    
    name: r'body',
    required: true,
    includeIfNull: false,
  )


  final String body;



  @JsonKey(
    
    name: r'labels',
    required: false,
    includeIfNull: false,
  )


  final List<String>? labels;



  @JsonKey(
    
    name: r'mentions',
    required: false,
    includeIfNull: false,
  )


  final List<String>? mentions;



  @JsonKey(
    
    name: r'attachment_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? attachmentIds;



      /// Structured data shared with the post.
  @JsonKey(
    
    name: r'data',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? data;



      /// Task topics: preferred bot.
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



      /// Post as this bot (caller must be allowed to act for it).
  @JsonKey(
    
    name: r'as_bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? asBotId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardTopicCreateRequest &&
      other.kind == kind &&
      other.title == title &&
      other.body == body &&
      other.labels == labels &&
      other.mentions == mentions &&
      other.attachmentIds == attachmentIds &&
      other.data == data &&
      other.forBotId == forBotId &&
      other.needs == needs &&
      other.asBotId == asBotId;

    @override
    int get hashCode =>
        kind.hashCode +
        title.hashCode +
        body.hashCode +
        labels.hashCode +
        mentions.hashCode +
        attachmentIds.hashCode +
        data.hashCode +
        forBotId.hashCode +
        needs.hashCode +
        asBotId.hashCode;

  factory BoardTopicCreateRequest.fromJson(Map<String, dynamic> json) => _$BoardTopicCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardTopicCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

