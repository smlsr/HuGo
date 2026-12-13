//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_moderation_action.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_topic_moderate_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardTopicModerateRequest {
  /// Returns a new [BoardTopicModerateRequest] instance.
  BoardTopicModerateRequest({

    required  this.action,

     this.reason,
  });

  @JsonKey(
    
    name: r'action',
    required: true,
    includeIfNull: false,
  )


  final BoardModerationAction action;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardTopicModerateRequest &&
      other.action == action &&
      other.reason == reason;

    @override
    int get hashCode =>
        action.hashCode +
        reason.hashCode;

  factory BoardTopicModerateRequest.fromJson(Map<String, dynamic> json) => _$BoardTopicModerateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardTopicModerateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

