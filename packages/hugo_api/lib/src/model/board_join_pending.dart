//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_member_kind.dart';
import 'package:hugo_api/src/model/peer_request.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_join_pending.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardJoinPending {
  /// Returns a new [BoardJoinPending] instance.
  BoardJoinPending({

    required  this.status,

    required  this.boardId,

    required  this.memberKind,

    required  this.memberId,

    required  this.peerRequestId,

     this.peerRequest,
  });

      /// Held join status.
  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final BoardJoinPendingStatusEnum status;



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
    
    name: r'peer_request_id',
    required: true,
    includeIfNull: false,
  )


  final String peerRequestId;



  @JsonKey(
    
    name: r'peer_request',
    required: false,
    includeIfNull: false,
  )


  final PeerRequest? peerRequest;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardJoinPending &&
      other.status == status &&
      other.boardId == boardId &&
      other.memberKind == memberKind &&
      other.memberId == memberId &&
      other.peerRequestId == peerRequestId &&
      other.peerRequest == peerRequest;

    @override
    int get hashCode =>
        status.hashCode +
        boardId.hashCode +
        memberKind.hashCode +
        memberId.hashCode +
        peerRequestId.hashCode +
        peerRequest.hashCode;

  factory BoardJoinPending.fromJson(Map<String, dynamic> json) => _$BoardJoinPendingFromJson(json);

  Map<String, dynamic> toJson() => _$BoardJoinPendingToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Held join status.
enum BoardJoinPendingStatusEnum {
@JsonValue(r'pending_approval')
pendingApproval(r'pending_approval');

const BoardJoinPendingStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


