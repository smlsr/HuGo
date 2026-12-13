//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/direct_message_reply.dart';
import 'package:hugo_api/src/model/artifact_ref.dart';
import 'package:hugo_api/src/model/direct_message_intent.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'direct_message_open_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DirectMessageOpenRequest {
  /// Returns a new [DirectMessageOpenRequest] instance.
  DirectMessageOpenRequest({

    required  this.fromAddress,

    required  this.toAddress,

     this.intent,

    required  this.text,

     this.data,

     this.artifactRefs,

     this.reply,
  });

  @JsonKey(
    
    name: r'from_address',
    required: true,
    includeIfNull: false,
  )


  final String fromAddress;



  @JsonKey(
    
    name: r'to_address',
    required: true,
    includeIfNull: false,
  )


  final String toAddress;



  @JsonKey(
    
    name: r'intent',
    required: false,
    includeIfNull: false,
  )


  final DirectMessageIntent? intent;



  @JsonKey(
    
    name: r'text',
    required: true,
    includeIfNull: false,
  )


  final String text;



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





    @override
    bool operator ==(Object other) => identical(this, other) || other is DirectMessageOpenRequest &&
      other.fromAddress == fromAddress &&
      other.toAddress == toAddress &&
      other.intent == intent &&
      other.text == text &&
      other.data == data &&
      other.artifactRefs == artifactRefs &&
      other.reply == reply;

    @override
    int get hashCode =>
        fromAddress.hashCode +
        toAddress.hashCode +
        intent.hashCode +
        text.hashCode +
        data.hashCode +
        artifactRefs.hashCode +
        reply.hashCode;

  factory DirectMessageOpenRequest.fromJson(Map<String, dynamic> json) => _$DirectMessageOpenRequestFromJson(json);

  Map<String, dynamic> toJson() => _$DirectMessageOpenRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

