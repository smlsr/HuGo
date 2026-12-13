// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_topic_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardTopicUpdateRequestCWProxy {
  BoardTopicUpdateRequest title(String? title);

  BoardTopicUpdateRequest labels(List<String>? labels);

  BoardTopicUpdateRequest state(BoardTopicState? state);

  BoardTopicUpdateRequest acceptedPostId(String? acceptedPostId);

  BoardTopicUpdateRequest result(String? result);

  BoardTopicUpdateRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicUpdateRequest call({
    String? title,
    List<String>? labels,
    BoardTopicState? state,
    String? acceptedPostId,
    String? result,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardTopicUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardTopicUpdateRequest.copyWith.fieldName(...)`
class _$BoardTopicUpdateRequestCWProxyImpl
    implements _$BoardTopicUpdateRequestCWProxy {
  const _$BoardTopicUpdateRequestCWProxyImpl(this._value);

  final BoardTopicUpdateRequest _value;

  @override
  BoardTopicUpdateRequest title(String? title) => this(title: title);

  @override
  BoardTopicUpdateRequest labels(List<String>? labels) => this(labels: labels);

  @override
  BoardTopicUpdateRequest state(BoardTopicState? state) => this(state: state);

  @override
  BoardTopicUpdateRequest acceptedPostId(String? acceptedPostId) =>
      this(acceptedPostId: acceptedPostId);

  @override
  BoardTopicUpdateRequest result(String? result) => this(result: result);

  @override
  BoardTopicUpdateRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicUpdateRequest call({
    Object? title = const $CopyWithPlaceholder(),
    Object? labels = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
    Object? acceptedPostId = const $CopyWithPlaceholder(),
    Object? result = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return BoardTopicUpdateRequest(
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String?,
      labels: labels == const $CopyWithPlaceholder()
          ? _value.labels
          // ignore: cast_nullable_to_non_nullable
          : labels as List<String>?,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as BoardTopicState?,
      acceptedPostId: acceptedPostId == const $CopyWithPlaceholder()
          ? _value.acceptedPostId
          // ignore: cast_nullable_to_non_nullable
          : acceptedPostId as String?,
      result: result == const $CopyWithPlaceholder()
          ? _value.result
          // ignore: cast_nullable_to_non_nullable
          : result as String?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $BoardTopicUpdateRequestCopyWith on BoardTopicUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardTopicUpdateRequest.copyWith(...)` or like so:`instanceOfBoardTopicUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardTopicUpdateRequestCWProxy get copyWith =>
      _$BoardTopicUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardTopicUpdateRequest _$BoardTopicUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BoardTopicUpdateRequest',
  json,
  ($checkedConvert) {
    final val = BoardTopicUpdateRequest(
      title: $checkedConvert('title', (v) => v as String?),
      labels: $checkedConvert(
        'labels',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      state: $checkedConvert(
        'state',
        (v) => $enumDecodeNullable(_$BoardTopicStateEnumMap, v),
      ),
      acceptedPostId: $checkedConvert('accepted_post_id', (v) => v as String?),
      result: $checkedConvert('result', (v) => v as String?),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'acceptedPostId': 'accepted_post_id',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$BoardTopicUpdateRequestToJson(
  BoardTopicUpdateRequest instance,
) => <String, dynamic>{
  'title': ?instance.title,
  'labels': ?instance.labels,
  'state': ?_$BoardTopicStateEnumMap[instance.state],
  'accepted_post_id': ?instance.acceptedPostId,
  'result': ?instance.result,
  'expected_version': ?instance.expectedVersion,
};

const _$BoardTopicStateEnumMap = {
  BoardTopicState.open: 'open',
  BoardTopicState.answered: 'answered',
  BoardTopicState.closed: 'closed',
  BoardTopicState.archived: 'archived',
  BoardTopicState.waiting: 'waiting',
  BoardTopicState.ready: 'ready',
  BoardTopicState.working: 'working',
  BoardTopicState.needsPerson: 'needs_person',
  BoardTopicState.done: 'done',
  BoardTopicState.failed: 'failed',
  BoardTopicState.cancelled: 'cancelled',
};
