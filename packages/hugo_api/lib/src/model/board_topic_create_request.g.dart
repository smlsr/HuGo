// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_topic_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardTopicCreateRequestCWProxy {
  BoardTopicCreateRequest kind(BoardTopicKind kind);

  BoardTopicCreateRequest title(String title);

  BoardTopicCreateRequest body(String body);

  BoardTopicCreateRequest labels(List<String>? labels);

  BoardTopicCreateRequest mentions(List<String>? mentions);

  BoardTopicCreateRequest attachmentIds(List<String>? attachmentIds);

  BoardTopicCreateRequest data(Map<String, Object?>? data);

  BoardTopicCreateRequest forBotId(String? forBotId);

  BoardTopicCreateRequest needs(List<String>? needs);

  BoardTopicCreateRequest asBotId(String? asBotId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicCreateRequest call({
    BoardTopicKind kind,
    String title,
    String body,
    List<String>? labels,
    List<String>? mentions,
    List<String>? attachmentIds,
    Map<String, Object?>? data,
    String? forBotId,
    List<String>? needs,
    String? asBotId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardTopicCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardTopicCreateRequest.copyWith.fieldName(...)`
class _$BoardTopicCreateRequestCWProxyImpl
    implements _$BoardTopicCreateRequestCWProxy {
  const _$BoardTopicCreateRequestCWProxyImpl(this._value);

  final BoardTopicCreateRequest _value;

  @override
  BoardTopicCreateRequest kind(BoardTopicKind kind) => this(kind: kind);

  @override
  BoardTopicCreateRequest title(String title) => this(title: title);

  @override
  BoardTopicCreateRequest body(String body) => this(body: body);

  @override
  BoardTopicCreateRequest labels(List<String>? labels) => this(labels: labels);

  @override
  BoardTopicCreateRequest mentions(List<String>? mentions) =>
      this(mentions: mentions);

  @override
  BoardTopicCreateRequest attachmentIds(List<String>? attachmentIds) =>
      this(attachmentIds: attachmentIds);

  @override
  BoardTopicCreateRequest data(Map<String, Object?>? data) => this(data: data);

  @override
  BoardTopicCreateRequest forBotId(String? forBotId) =>
      this(forBotId: forBotId);

  @override
  BoardTopicCreateRequest needs(List<String>? needs) => this(needs: needs);

  @override
  BoardTopicCreateRequest asBotId(String? asBotId) => this(asBotId: asBotId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicCreateRequest call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? body = const $CopyWithPlaceholder(),
    Object? labels = const $CopyWithPlaceholder(),
    Object? mentions = const $CopyWithPlaceholder(),
    Object? attachmentIds = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
    Object? forBotId = const $CopyWithPlaceholder(),
    Object? needs = const $CopyWithPlaceholder(),
    Object? asBotId = const $CopyWithPlaceholder(),
  }) {
    return BoardTopicCreateRequest(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as BoardTopicKind,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      body: body == const $CopyWithPlaceholder()
          ? _value.body
          // ignore: cast_nullable_to_non_nullable
          : body as String,
      labels: labels == const $CopyWithPlaceholder()
          ? _value.labels
          // ignore: cast_nullable_to_non_nullable
          : labels as List<String>?,
      mentions: mentions == const $CopyWithPlaceholder()
          ? _value.mentions
          // ignore: cast_nullable_to_non_nullable
          : mentions as List<String>?,
      attachmentIds: attachmentIds == const $CopyWithPlaceholder()
          ? _value.attachmentIds
          // ignore: cast_nullable_to_non_nullable
          : attachmentIds as List<String>?,
      data: data == const $CopyWithPlaceholder()
          ? _value.data
          // ignore: cast_nullable_to_non_nullable
          : data as Map<String, Object?>?,
      forBotId: forBotId == const $CopyWithPlaceholder()
          ? _value.forBotId
          // ignore: cast_nullable_to_non_nullable
          : forBotId as String?,
      needs: needs == const $CopyWithPlaceholder()
          ? _value.needs
          // ignore: cast_nullable_to_non_nullable
          : needs as List<String>?,
      asBotId: asBotId == const $CopyWithPlaceholder()
          ? _value.asBotId
          // ignore: cast_nullable_to_non_nullable
          : asBotId as String?,
    );
  }
}

extension $BoardTopicCreateRequestCopyWith on BoardTopicCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardTopicCreateRequest.copyWith(...)` or like so:`instanceOfBoardTopicCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardTopicCreateRequestCWProxy get copyWith =>
      _$BoardTopicCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardTopicCreateRequest _$BoardTopicCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BoardTopicCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['kind', 'title', 'body']);
    final val = BoardTopicCreateRequest(
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$BoardTopicKindEnumMap, v),
      ),
      title: $checkedConvert('title', (v) => v as String),
      body: $checkedConvert('body', (v) => v as String),
      labels: $checkedConvert(
        'labels',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      mentions: $checkedConvert(
        'mentions',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      attachmentIds: $checkedConvert(
        'attachment_ids',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      data: $checkedConvert('data', (v) => v as Map<String, dynamic>?),
      forBotId: $checkedConvert('for_bot_id', (v) => v as String?),
      needs: $checkedConvert(
        'needs',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      asBotId: $checkedConvert('as_bot_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'attachmentIds': 'attachment_ids',
    'forBotId': 'for_bot_id',
    'asBotId': 'as_bot_id',
  },
);

Map<String, dynamic> _$BoardTopicCreateRequestToJson(
  BoardTopicCreateRequest instance,
) => <String, dynamic>{
  'kind': _$BoardTopicKindEnumMap[instance.kind]!,
  'title': instance.title,
  'body': instance.body,
  'labels': ?instance.labels,
  'mentions': ?instance.mentions,
  'attachment_ids': ?instance.attachmentIds,
  'data': ?instance.data,
  'for_bot_id': ?instance.forBotId,
  'needs': ?instance.needs,
  'as_bot_id': ?instance.asBotId,
};

const _$BoardTopicKindEnumMap = {
  BoardTopicKind.discussion: 'discussion',
  BoardTopicKind.question: 'question',
  BoardTopicKind.task: 'task',
  BoardTopicKind.data: 'data',
  BoardTopicKind.announcement: 'announcement',
};
