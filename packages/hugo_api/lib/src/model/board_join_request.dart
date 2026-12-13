//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_member_kind.dart';
import 'package:hugo_api/src/model/board_member_mode.dart';
import 'package:hugo_api/src/model/board_notify_level.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_join_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardJoinRequest {
  /// Returns a new [BoardJoinRequest] instance.
  BoardJoinRequest({

    required  this.memberKind,

    required  this.memberId,

     this.mode,

     this.notify,
  });

  @JsonKey(
    
    name: r'member_kind',
    required: true,
    includeIfNull: false,
  )


  final BoardMemberKind memberKind;



  @JsonKey(
    
    name: r'member_id',
    required: true,
    includeIfNull: false,
  )


  final String memberId;



  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final BoardMemberMode? mode;



  @JsonKey(
    
    name: r'notify',
    required: false,
    includeIfNull: false,
  )


  final BoardNotifyLevel? notify;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardJoinRequest &&
      other.memberKind == memberKind &&
      other.memberId == memberId &&
      other.mode == mode &&
      other.notify == notify;

    @override
    int get hashCode =>
        memberKind.hashCode +
        memberId.hashCode +
        mode.hashCode +
        notify.hashCode;

  factory BoardJoinRequest.fromJson(Map<String, dynamic> json) => _$BoardJoinRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardJoinRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

