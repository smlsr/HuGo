//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_post_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardPostCreateRequest {
  /// Returns a new [BoardPostCreateRequest] instance.
  BoardPostCreateRequest({

    required  this.body,

     this.replyToPostId,

     this.mentions,

     this.attachmentIds,

     this.data,

     this.asBotId,
  });

  @JsonKey(
    
    name: r'body',
    required: true,
    includeIfNull: false,
  )


  final String body;



  @JsonKey(
    
    name: r'reply_to_post_id',
    required: false,
    includeIfNull: false,
  )


  final String? replyToPostId;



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



  @JsonKey(
    
    name: r'data',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? data;



  @JsonKey(
    
    name: r'as_bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? asBotId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardPostCreateRequest &&
      other.body == body &&
      other.replyToPostId == replyToPostId &&
      other.mentions == mentions &&
      other.attachmentIds == attachmentIds &&
      other.data == data &&
      other.asBotId == asBotId;

    @override
    int get hashCode =>
        body.hashCode +
        replyToPostId.hashCode +
        mentions.hashCode +
        attachmentIds.hashCode +
        data.hashCode +
        asBotId.hashCode;

  factory BoardPostCreateRequest.fromJson(Map<String, dynamic> json) => _$BoardPostCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardPostCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

