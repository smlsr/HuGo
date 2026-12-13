//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_post_moderation_action.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_post_moderate_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardPostModerateRequest {
  /// Returns a new [BoardPostModerateRequest] instance.
  BoardPostModerateRequest({

    required  this.action,

     this.reason,
  });

  @JsonKey(
    
    name: r'action',
    required: true,
    includeIfNull: false,
  )


  final BoardPostModerationAction action;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardPostModerateRequest &&
      other.action == action &&
      other.reason == reason;

    @override
    int get hashCode =>
        action.hashCode +
        reason.hashCode;

  factory BoardPostModerateRequest.fromJson(Map<String, dynamic> json) => _$BoardPostModerateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardPostModerateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

