// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_member.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardMemberCWProxy {
  BoardMember boardId(String boardId);

  BoardMember memberKind(BoardMemberKind memberKind);

  BoardMember memberId(String memberId);

  BoardMember memberAccountId(String? memberAccountId);

  BoardMember address(String? address);

  BoardMember mode(BoardMemberMode mode);

  BoardMember notify(BoardNotifyLevel? notify);

  BoardMember topicKinds(List<BoardTopicKind>? topicKinds);

  BoardMember labels(List<String>? labels);

  BoardMember via(BoardMemberViaEnum? via);

  BoardMember joinedAt(DateTime? joinedAt);

  BoardMember leftAt(DateTime? leftAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardMember(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardMember(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardMember call({
    String boardId,
    BoardMemberKind memberKind,
    String memberId,
    String? memberAccountId,
    String? address,
    BoardMemberMode mode,
    BoardNotifyLevel? notify,
    List<BoardTopicKind>? topicKinds,
    List<String>? labels,
    BoardMemberViaEnum? via,
    DateTime? joinedAt,
    DateTime? leftAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardMember.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardMember.copyWith.fieldName(...)`
class _$BoardMemberCWProxyImpl implements _$BoardMemberCWProxy {
  const _$BoardMemberCWProxyImpl(this._value);

  final BoardMember _value;

  @override
  BoardMember boardId(String boardId) => this(boardId: boardId);

  @override
  BoardMember memberKind(BoardMemberKind memberKind) =>
      this(memberKind: memberKind);

  @override
  BoardMember memberId(String memberId) => this(memberId: memberId);

  @override
  BoardMember memberAccountId(String? memberAccountId) =>
      this(memberAccountId: memberAccountId);

  @override
  BoardMember address(String? address) => this(address: address);

  @override
  BoardMember mode(BoardMemberMode mode) => this(mode: mode);

  @override
  BoardMember notify(BoardNotifyLevel? notify) => this(notify: notify);

  @override
  BoardMember topicKinds(List<BoardTopicKind>? topicKinds) =>
      this(topicKinds: topicKinds);

  @override
  BoardMember labels(List<String>? labels) => this(labels: labels);

  @override
  BoardMember via(BoardMemberViaEnum? via) => this(via: via);

  @override
  BoardMember joinedAt(DateTime? joinedAt) => this(joinedAt: joinedAt);

  @override
  BoardMember leftAt(DateTime? leftAt) => this(leftAt: leftAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardMember(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardMember(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardMember call({
    Object? boardId = const $CopyWithPlaceholder(),
    Object? memberKind = const $CopyWithPlaceholder(),
    Object? memberId = const $CopyWithPlaceholder(),
    Object? memberAccountId = const $CopyWithPlaceholder(),
    Object? address = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? notify = const $CopyWithPlaceholder(),
    Object? topicKinds = const $CopyWithPlaceholder(),
    Object? labels = const $CopyWithPlaceholder(),
    Object? via = const $CopyWithPlaceholder(),
    Object? joinedAt = const $CopyWithPlaceholder(),
    Object? leftAt = const $CopyWithPlaceholder(),
  }) {
    return BoardMember(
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
      memberAccountId: memberAccountId == const $CopyWithPlaceholder()
          ? _value.memberAccountId
          // ignore: cast_nullable_to_non_nullable
          : memberAccountId as String?,
      address: address == const $CopyWithPlaceholder()
          ? _value.address
          // ignore: cast_nullable_to_non_nullable
          : address as String?,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as BoardMemberMode,
      notify: notify == const $CopyWithPlaceholder()
          ? _value.notify
          // ignore: cast_nullable_to_non_nullable
          : notify as BoardNotifyLevel?,
      topicKinds: topicKinds == const $CopyWithPlaceholder()
          ? _value.topicKinds
          // ignore: cast_nullable_to_non_nullable
          : topicKinds as List<BoardTopicKind>?,
      labels: labels == const $CopyWithPlaceholder()
          ? _value.labels
          // ignore: cast_nullable_to_non_nullable
          : labels as List<String>?,
      via: via == const $CopyWithPlaceholder()
          ? _value.via
          // ignore: cast_nullable_to_non_nullable
          : via as BoardMemberViaEnum?,
      joinedAt: joinedAt == const $CopyWithPlaceholder()
          ? _value.joinedAt
          // ignore: cast_nullable_to_non_nullable
          : joinedAt as DateTime?,
      leftAt: leftAt == const $CopyWithPlaceholder()
          ? _value.leftAt
          // ignore: cast_nullable_to_non_nullable
          : leftAt as DateTime?,
    );
  }
}

extension $BoardMemberCopyWith on BoardMember {
  /// Returns a callable class that can be used as follows: `instanceOfBoardMember.copyWith(...)` or like so:`instanceOfBoardMember.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardMemberCWProxy get copyWith => _$BoardMemberCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardMember _$BoardMemberFromJson(Map<String, dynamic> json) => $checkedCreate(
  'BoardMember',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['board_id', 'member_kind', 'member_id', 'mode'],
    );
    final val = BoardMember(
      boardId: $checkedConvert('board_id', (v) => v as String),
      memberKind: $checkedConvert(
        'member_kind',
        (v) => $enumDecode(_$BoardMemberKindEnumMap, v),
      ),
      memberId: $checkedConvert('member_id', (v) => v as String),
      memberAccountId: $checkedConvert(
        'member_account_id',
        (v) => v as String?,
      ),
      address: $checkedConvert('address', (v) => v as String?),
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecode(_$BoardMemberModeEnumMap, v),
      ),
      notify: $checkedConvert(
        'notify',
        (v) => $enumDecodeNullable(_$BoardNotifyLevelEnumMap, v),
      ),
      topicKinds: $checkedConvert(
        'topic_kinds',
        (v) => (v as List<dynamic>?)
            ?.map((e) => $enumDecode(_$BoardTopicKindEnumMap, e))
            .toList(),
      ),
      labels: $checkedConvert(
        'labels',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      via: $checkedConvert(
        'via',
        (v) => $enumDecodeNullable(_$BoardMemberViaEnumEnumMap, v),
      ),
      joinedAt: $checkedConvert(
        'joined_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      leftAt: $checkedConvert(
        'left_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'boardId': 'board_id',
    'memberKind': 'member_kind',
    'memberId': 'member_id',
    'memberAccountId': 'member_account_id',
    'topicKinds': 'topic_kinds',
    'joinedAt': 'joined_at',
    'leftAt': 'left_at',
  },
);

Map<String, dynamic> _$BoardMemberToJson(BoardMember instance) =>
    <String, dynamic>{
      'board_id': instance.boardId,
      'member_kind': _$BoardMemberKindEnumMap[instance.memberKind]!,
      'member_id': instance.memberId,
      'member_account_id': ?instance.memberAccountId,
      'address': ?instance.address,
      'mode': _$BoardMemberModeEnumMap[instance.mode]!,
      'notify': ?_$BoardNotifyLevelEnumMap[instance.notify],
      'topic_kinds': ?instance.topicKinds
          ?.map((e) => _$BoardTopicKindEnumMap[e]!)
          .toList(),
      'labels': ?instance.labels,
      'via': ?_$BoardMemberViaEnumEnumMap[instance.via],
      'joined_at': ?instance.joinedAt?.toIso8601String(),
      'left_at': ?instance.leftAt?.toIso8601String(),
    };

const _$BoardMemberKindEnumMap = {
  BoardMemberKind.user: 'user',
  BoardMemberKind.bot: 'bot',
};

const _$BoardMemberModeEnumMap = {
  BoardMemberMode.subscribed: 'subscribed',
  BoardMemberMode.digest: 'digest',
  BoardMemberMode.muted: 'muted',
};

const _$BoardNotifyLevelEnumMap = {
  BoardNotifyLevel.all: 'all',
  BoardNotifyLevel.mentions: 'mentions',
  BoardNotifyLevel.none: 'none',
};

const _$BoardTopicKindEnumMap = {
  BoardTopicKind.discussion: 'discussion',
  BoardTopicKind.question: 'question',
  BoardTopicKind.task: 'task',
  BoardTopicKind.data: 'data',
  BoardTopicKind.announcement: 'announcement',
};

const _$BoardMemberViaEnumEnumMap = {
  BoardMemberViaEnum.auto: 'auto',
  BoardMemberViaEnum.self: 'self',
  BoardMemberViaEnum.invite: 'invite',
};
