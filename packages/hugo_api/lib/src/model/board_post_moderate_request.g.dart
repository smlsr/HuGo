// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_post_moderate_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardPostModerateRequestCWProxy {
  BoardPostModerateRequest action(BoardPostModerationAction action);

  BoardPostModerateRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPostModerateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPostModerateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPostModerateRequest call({
    BoardPostModerationAction action,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardPostModerateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardPostModerateRequest.copyWith.fieldName(...)`
class _$BoardPostModerateRequestCWProxyImpl
    implements _$BoardPostModerateRequestCWProxy {
  const _$BoardPostModerateRequestCWProxyImpl(this._value);

  final BoardPostModerateRequest _value;

  @override
  BoardPostModerateRequest action(BoardPostModerationAction action) =>
      this(action: action);

  @override
  BoardPostModerateRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPostModerateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPostModerateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPostModerateRequest call({
    Object? action = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return BoardPostModerateRequest(
      action: action == const $CopyWithPlaceholder()
          ? _value.action
          // ignore: cast_nullable_to_non_nullable
          : action as BoardPostModerationAction,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $BoardPostModerateRequestCopyWith on BoardPostModerateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardPostModerateRequest.copyWith(...)` or like so:`instanceOfBoardPostModerateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardPostModerateRequestCWProxy get copyWith =>
      _$BoardPostModerateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardPostModerateRequest _$BoardPostModerateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('BoardPostModerateRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['action']);
  final val = BoardPostModerateRequest(
    action: $checkedConvert(
      'action',
      (v) => $enumDecode(_$BoardPostModerationActionEnumMap, v),
    ),
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$BoardPostModerateRequestToJson(
  BoardPostModerateRequest instance,
) => <String, dynamic>{
  'action': _$BoardPostModerationActionEnumMap[instance.action]!,
  'reason': ?instance.reason,
};

const _$BoardPostModerationActionEnumMap = {
  BoardPostModerationAction.hide_: 'hide',
  BoardPostModerationAction.unhide: 'unhide',
  BoardPostModerationAction.approve: 'approve',
};
