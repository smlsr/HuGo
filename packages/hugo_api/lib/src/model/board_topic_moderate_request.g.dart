// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_topic_moderate_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardTopicModerateRequestCWProxy {
  BoardTopicModerateRequest action(BoardModerationAction action);

  BoardTopicModerateRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicModerateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicModerateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicModerateRequest call({
    BoardModerationAction action,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardTopicModerateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardTopicModerateRequest.copyWith.fieldName(...)`
class _$BoardTopicModerateRequestCWProxyImpl
    implements _$BoardTopicModerateRequestCWProxy {
  const _$BoardTopicModerateRequestCWProxyImpl(this._value);

  final BoardTopicModerateRequest _value;

  @override
  BoardTopicModerateRequest action(BoardModerationAction action) =>
      this(action: action);

  @override
  BoardTopicModerateRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicModerateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicModerateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicModerateRequest call({
    Object? action = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return BoardTopicModerateRequest(
      action: action == const $CopyWithPlaceholder()
          ? _value.action
          // ignore: cast_nullable_to_non_nullable
          : action as BoardModerationAction,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $BoardTopicModerateRequestCopyWith on BoardTopicModerateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardTopicModerateRequest.copyWith(...)` or like so:`instanceOfBoardTopicModerateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardTopicModerateRequestCWProxy get copyWith =>
      _$BoardTopicModerateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardTopicModerateRequest _$BoardTopicModerateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('BoardTopicModerateRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['action']);
  final val = BoardTopicModerateRequest(
    action: $checkedConvert(
      'action',
      (v) => $enumDecode(_$BoardModerationActionEnumMap, v),
    ),
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$BoardTopicModerateRequestToJson(
  BoardTopicModerateRequest instance,
) => <String, dynamic>{
  'action': _$BoardModerationActionEnumMap[instance.action]!,
  'reason': ?instance.reason,
};

const _$BoardModerationActionEnumMap = {
  BoardModerationAction.lock: 'lock',
  BoardModerationAction.unlock: 'unlock',
  BoardModerationAction.pin: 'pin',
  BoardModerationAction.unpin: 'unpin',
  BoardModerationAction.hide_: 'hide',
  BoardModerationAction.unhide: 'unhide',
  BoardModerationAction.archive: 'archive',
  BoardModerationAction.reopen: 'reopen',
};
