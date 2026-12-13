// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_subscription_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardSubscriptionPutRequestCWProxy {
  BoardSubscriptionPutRequest mode(BoardMemberMode mode);

  BoardSubscriptionPutRequest notify(BoardNotifyLevel? notify);

  BoardSubscriptionPutRequest topicKinds(List<BoardTopicKind>? topicKinds);

  BoardSubscriptionPutRequest labels(List<String>? labels);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardSubscriptionPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardSubscriptionPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardSubscriptionPutRequest call({
    BoardMemberMode mode,
    BoardNotifyLevel? notify,
    List<BoardTopicKind>? topicKinds,
    List<String>? labels,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardSubscriptionPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardSubscriptionPutRequest.copyWith.fieldName(...)`
class _$BoardSubscriptionPutRequestCWProxyImpl
    implements _$BoardSubscriptionPutRequestCWProxy {
  const _$BoardSubscriptionPutRequestCWProxyImpl(this._value);

  final BoardSubscriptionPutRequest _value;

  @override
  BoardSubscriptionPutRequest mode(BoardMemberMode mode) => this(mode: mode);

  @override
  BoardSubscriptionPutRequest notify(BoardNotifyLevel? notify) =>
      this(notify: notify);

  @override
  BoardSubscriptionPutRequest topicKinds(List<BoardTopicKind>? topicKinds) =>
      this(topicKinds: topicKinds);

  @override
  BoardSubscriptionPutRequest labels(List<String>? labels) =>
      this(labels: labels);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardSubscriptionPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardSubscriptionPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardSubscriptionPutRequest call({
    Object? mode = const $CopyWithPlaceholder(),
    Object? notify = const $CopyWithPlaceholder(),
    Object? topicKinds = const $CopyWithPlaceholder(),
    Object? labels = const $CopyWithPlaceholder(),
  }) {
    return BoardSubscriptionPutRequest(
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
    );
  }
}

extension $BoardSubscriptionPutRequestCopyWith on BoardSubscriptionPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardSubscriptionPutRequest.copyWith(...)` or like so:`instanceOfBoardSubscriptionPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardSubscriptionPutRequestCWProxy get copyWith =>
      _$BoardSubscriptionPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardSubscriptionPutRequest _$BoardSubscriptionPutRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BoardSubscriptionPutRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['mode']);
    final val = BoardSubscriptionPutRequest(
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
    );
    return val;
  },
  fieldKeyMap: const {'topicKinds': 'topic_kinds'},
);

Map<String, dynamic> _$BoardSubscriptionPutRequestToJson(
  BoardSubscriptionPutRequest instance,
) => <String, dynamic>{
  'mode': _$BoardMemberModeEnumMap[instance.mode]!,
  'notify': ?_$BoardNotifyLevelEnumMap[instance.notify],
  'topic_kinds': ?instance.topicKinds
      ?.map((e) => _$BoardTopicKindEnumMap[e]!)
      .toList(),
  'labels': ?instance.labels,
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
