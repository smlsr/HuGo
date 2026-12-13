//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_topic_kind.dart';
import 'package:hugo_api/src/model/board_member_kind.dart';
import 'package:hugo_api/src/model/board_member_mode.dart';
import 'package:hugo_api/src/model/board_notify_level.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_member.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardMember {
  /// Returns a new [BoardMember] instance.
  BoardMember({

    required  this.boardId,

    required  this.memberKind,

    required  this.memberId,

     this.memberAccountId,

     this.address,

    required  this.mode,

     this.notify,

     this.topicKinds,

     this.labels,

     this.via,

     this.joinedAt,

     this.leftAt,
  });

  @JsonKey(
    
    name: r'board_id',
    required: true,
    includeIfNull: false,
  )


  final String boardId;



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
    
    name: r'member_account_id',
    required: false,
    includeIfNull: false,
  )


  final String? memberAccountId;



  @JsonKey(
    
    name: r'address',
    required: false,
    includeIfNull: false,
  )


  final String? address;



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



      /// How membership began.
  @JsonKey(
    
    name: r'via',
    required: false,
    includeIfNull: false,
  )


  final BoardMemberViaEnum? via;



  @JsonKey(
    
    name: r'joined_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? joinedAt;



  @JsonKey(
    
    name: r'left_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? leftAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardMember &&
      other.boardId == boardId &&
      other.memberKind == memberKind &&
      other.memberId == memberId &&
      other.memberAccountId == memberAccountId &&
      other.address == address &&
      other.mode == mode &&
      other.notify == notify &&
      other.topicKinds == topicKinds &&
      other.labels == labels &&
      other.via == via &&
      other.joinedAt == joinedAt &&
      other.leftAt == leftAt;

    @override
    int get hashCode =>
        boardId.hashCode +
        memberKind.hashCode +
        memberId.hashCode +
        memberAccountId.hashCode +
        address.hashCode +
        mode.hashCode +
        notify.hashCode +
        topicKinds.hashCode +
        labels.hashCode +
        via.hashCode +
        joinedAt.hashCode +
        leftAt.hashCode;

  factory BoardMember.fromJson(Map<String, dynamic> json) => _$BoardMemberFromJson(json);

  Map<String, dynamic> toJson() => _$BoardMemberToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// How membership began.
enum BoardMemberViaEnum {
@JsonValue(r'auto')
auto(r'auto'),
@JsonValue(r'self')
self(r'self'),
@JsonValue(r'invite')
invite(r'invite');

const BoardMemberViaEnum(this.value);

final String value;

@override
String toString() => value;
}


