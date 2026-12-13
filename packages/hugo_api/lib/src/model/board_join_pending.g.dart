// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_join_pending.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardJoinPendingCWProxy {
  BoardJoinPending status(BoardJoinPendingStatusEnum status);

  BoardJoinPending boardId(String boardId);

  BoardJoinPending memberKind(BoardMemberKind memberKind);

  BoardJoinPending memberId(String memberId);

  BoardJoinPending peerRequestId(String peerRequestId);

  BoardJoinPending peerRequest(PeerRequest? peerRequest);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardJoinPending(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardJoinPending(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardJoinPending call({
    BoardJoinPendingStatusEnum status,
    String boardId,
    BoardMemberKind memberKind,
    String memberId,
    String peerRequestId,
    PeerRequest? peerRequest,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardJoinPending.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardJoinPending.copyWith.fieldName(...)`
class _$BoardJoinPendingCWProxyImpl implements _$BoardJoinPendingCWProxy {
  const _$BoardJoinPendingCWProxyImpl(this._value);

  final BoardJoinPending _value;

  @override
  BoardJoinPending status(BoardJoinPendingStatusEnum status) =>
      this(status: status);

  @override
  BoardJoinPending boardId(String boardId) => this(boardId: boardId);

  @override
  BoardJoinPending memberKind(BoardMemberKind memberKind) =>
      this(memberKind: memberKind);

  @override
  BoardJoinPending memberId(String memberId) => this(memberId: memberId);

  @override
  BoardJoinPending peerRequestId(String peerRequestId) =>
      this(peerRequestId: peerRequestId);

  @override
  BoardJoinPending peerRequest(PeerRequest? peerRequest) =>
      this(peerRequest: peerRequest);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardJoinPending(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardJoinPending(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardJoinPending call({
    Object? status = const $CopyWithPlaceholder(),
    Object? boardId = const $CopyWithPlaceholder(),
    Object? memberKind = const $CopyWithPlaceholder(),
    Object? memberId = const $CopyWithPlaceholder(),
    Object? peerRequestId = const $CopyWithPlaceholder(),
    Object? peerRequest = const $CopyWithPlaceholder(),
  }) {
    return BoardJoinPending(
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as BoardJoinPendingStatusEnum,
      boardId: boardId == const $CopyWithPlaceholder()
          ? _value.boardId
          // ignore: cast_nullable_to_non_nullable
          : boardId as String,
      memberKind: memberKind == const $CopyWithPlaceholder()
          ? _value.memberKind
          // ignore: cast_nullable_to_non_nullable
          : memberKind as BoardMemberKind,
      memberId: memberId == const $CopyWithPlaceholder()
          ? _value.memberId
          // ignore: cast_nullable_to_non_nullable
          : memberId as String,
      peerRequestId: peerRequestId == const $CopyWithPlaceholder()
          ? _value.peerRequestId
          // ignore: cast_nullable_to_non_nullable
          : peerRequestId as String,
      peerRequest: peerRequest == const $CopyWithPlaceholder()
          ? _value.peerRequest
          // ignore: cast_nullable_to_non_nullable
          : peerRequest as PeerRequest?,
    );
  }
}

extension $BoardJoinPendingCopyWith on BoardJoinPending {
  /// Returns a callable class that can be used as follows: `instanceOfBoardJoinPending.copyWith(...)` or like so:`instanceOfBoardJoinPending.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardJoinPendingCWProxy get copyWith => _$BoardJoinPendingCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardJoinPending _$BoardJoinPendingFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BoardJoinPending',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'status',
            'board_id',
            'member_kind',
            'member_id',
            'peer_request_id',
          ],
        );
        final val = BoardJoinPending(
          status: $checkedConvert(
            'status',
            (v) => $enumDecode(_$BoardJoinPendingStatusEnumEnumMap, v),
          ),
          boardId: $checkedConvert('board_id', (v) => v as String),
          memberKind: $checkedConvert(
            'member_kind',
            (v) => $enumDecode(_$BoardMemberKindEnumMap, v),
          ),
          memberId: $checkedConvert('member_id', (v) => v as String),
          peerRequestId: $checkedConvert('peer_request_id', (v) => v as String),
          peerRequest: $checkedConvert(
            'peer_request',
            (v) => v == null
                ? null
                : PeerRequest.fromJson(v as Map<String, dynamic>),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'boardId': 'board_id',
        'memberKind': 'member_kind',
        'memberId': 'member_id',
        'peerRequestId': 'peer_request_id',
        'peerRequest': 'peer_request',
      },
    );

Map<String, dynamic> _$BoardJoinPendingToJson(BoardJoinPending instance) =>
    <String, dynamic>{
      'status': _$BoardJoinPendingStatusEnumEnumMap[instance.status]!,
      'board_id': instance.boardId,
      'member_kind': _$BoardMemberKindEnumMap[instance.memberKind]!,
      'member_id': instance.memberId,
      'peer_request_id': instance.peerRequestId,
      'peer_request': ?instance.peerRequest?.toJson(),
    };

const _$BoardJoinPendingStatusEnumEnumMap = {
  BoardJoinPendingStatusEnum.pendingApproval: 'pending_approval',
};

const _$BoardMemberKindEnumMap = {
  BoardMemberKind.user: 'user',
  BoardMemberKind.bot: 'bot',
};
