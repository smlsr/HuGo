//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_topic_kind.dart';
import 'package:hugo_api/src/model/board_member_mode.dart';
import 'package:hugo_api/src/model/board_notify_level.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_subscription_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardSubscriptionPutRequest {
  /// Returns a new [BoardSubscriptionPutRequest] instance.
  BoardSubscriptionPutRequest({

    required  this.mode,

     this.notify,

     this.topicKinds,

     this.labels,
  });

  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final BoardMemberMode mode;



  @JsonKey(
    
    name: r'notify',
    required: false,
    includeIfNull: false,
  )


  final BoardNotifyLevel? notify;



  @JsonKey(
    
    name: r'topic_kinds',
    required: false,
    includeIfNull: false,
  )


  final List<BoardTopicKind>? topicKinds;



  @JsonKey(
    
    name: r'labels',
    required: false,
    includeIfNull: false,
  )


  final List<String>? labels;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardSubscriptionPutRequest &&
      other.mode == mode &&
      other.notify == notify &&
      other.topicKinds == topicKinds &&
      other.labels == labels;

    @override
    int get hashCode =>
        mode.hashCode +
        notify.hashCode +
        topicKinds.hashCode +
        labels.hashCode;

  factory BoardSubscriptionPutRequest.fromJson(Map<String, dynamic> json) => _$BoardSubscriptionPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardSubscriptionPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

