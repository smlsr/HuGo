//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_topic_state.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_topic_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardTopicUpdateRequest {
  /// Returns a new [BoardTopicUpdateRequest] instance.
  BoardTopicUpdateRequest({

     this.title,

     this.labels,

     this.state,

     this.acceptedPostId,

     this.result,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'title',
    required: false,
    includeIfNull: false,
  )


  final String? title;



  @JsonKey(
    
    name: r'labels',
    required: false,
    includeIfNull: false,
  )


  final List<String>? labels;



  @JsonKey(
    
    name: r'state',
    required: false,
    includeIfNull: false,
  )


  final BoardTopicState? state;



  @JsonKey(
    
    name: r'accepted_post_id',
    required: false,
    includeIfNull: false,
  )


  final String? acceptedPostId;



  @JsonKey(
    
    name: r'result',
    required: false,
    includeIfNull: false,
  )


  final String? result;



  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardTopicUpdateRequest &&
      other.title == title &&
      other.labels == labels &&
      other.state == state &&
      other.acceptedPostId == acceptedPostId &&
      other.result == result &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        title.hashCode +
        labels.hashCode +
        state.hashCode +
        acceptedPostId.hashCode +
        result.hashCode +
        expectedVersion.hashCode;

  factory BoardTopicUpdateRequest.fromJson(Map<String, dynamic> json) => _$BoardTopicUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardTopicUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

