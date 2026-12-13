// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_join_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardJoinRequestCWProxy {
  BoardJoinRequest memberKind(BoardMemberKind memberKind);

  BoardJoinRequest memberId(String memberId);

  BoardJoinRequest mode(BoardMemberMode? mode);

  BoardJoinRequest notify(BoardNotifyLevel? notify);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardJoinRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardJoinRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardJoinRequest call({
    BoardMemberKind memberKind,
    String memberId,
    BoardMemberMode? mode,
    BoardNotifyLevel? notify,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardJoinRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardJoinRequest.copyWith.fieldName(...)`
class _$BoardJoinRequestCWProxyImpl implements _$BoardJoinRequestCWProxy {
  const _$BoardJoinRequestCWProxyImpl(this._value);

  final BoardJoinRequest _value;

  @override
  BoardJoinRequest memberKind(BoardMemberKind memberKind) =>
      this(memberKind: memberKind);

  @override
  BoardJoinRequest memberId(String memberId) => this(memberId: memberId);

  @override
  BoardJoinRequest mode(BoardMemberMode? mode) => this(mode: mode);

  @override
  BoardJoinRequest notify(BoardNotifyLevel? notify) => this(notify: notify);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardJoinRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardJoinRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardJoinRequest call({
    Object? memberKind = const $CopyWithPlaceholder(),
    Object? memberId = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? notify = const $CopyWithPlaceholder(),
  }) {
    return BoardJoinRequest(
      memberKind: memberKind == const $CopyWithPlaceholder()
          ? _value.memberKind
          // ignore: cast_nullable_to_non_nullable
          : memberKind as BoardMemberKind,
      memberId: memberId == const $CopyWithPlaceholder()
          ? _value.memberId
          // ignore: cast_nullable_to_non_nullable
          : memberId as String,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as BoardMemberMode?,
      notify: notify == const $CopyWithPlaceholder()
          ? _value.notify
          // ignore: cast_nullable_to_non_nullable
          : notify as BoardNotifyLevel?,
    );
  }
}

extension $BoardJoinRequestCopyWith on BoardJoinRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardJoinRequest.copyWith(...)` or like so:`instanceOfBoardJoinRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardJoinRequestCWProxy get copyWith => _$BoardJoinRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardJoinRequest _$BoardJoinRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BoardJoinRequest',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['member_kind', 'member_id']);
        final val = BoardJoinRequest(
          memberKind: $checkedConvert(
            'member_kind',
            (v) => $enumDecode(_$BoardMemberKindEnumMap, v),
          ),
          memberId: $checkedConvert('member_id', (v) => v as String),
          mode: $checkedConvert(
            'mode',
            (v) => $enumDecodeNullable(_$BoardMemberModeEnumMap, v),
          ),
          notify: $checkedConvert(
            'notify',
            (v) => $enumDecodeNullable(_$BoardNotifyLevelEnumMap, v),
          ),
        );
        return val;
      },
      fieldKeyMap: const {'memberKind': 'member_kind', 'memberId': 'member_id'},
    );

Map<String, dynamic> _$BoardJoinRequestToJson(BoardJoinRequest instance) =>
    <String, dynamic>{
      'member_kind': _$BoardMemberKindEnumMap[instance.memberKind]!,
      'member_id': instance.memberId,
      'mode': ?_$BoardMemberModeEnumMap[instance.mode],
      'notify': ?_$BoardNotifyLevelEnumMap[instance.notify],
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
