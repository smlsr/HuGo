// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_post_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardPostCreateRequestCWProxy {
  BoardPostCreateRequest body(String body);

  BoardPostCreateRequest replyToPostId(String? replyToPostId);

  BoardPostCreateRequest mentions(List<String>? mentions);

  BoardPostCreateRequest attachmentIds(List<String>? attachmentIds);

  BoardPostCreateRequest data(Map<String, Object?>? data);

  BoardPostCreateRequest asBotId(String? asBotId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPostCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPostCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPostCreateRequest call({
    String body,
    String? replyToPostId,
    List<String>? mentions,
    List<String>? attachmentIds,
    Map<String, Object?>? data,
    String? asBotId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardPostCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardPostCreateRequest.copyWith.fieldName(...)`
class _$BoardPostCreateRequestCWProxyImpl
    implements _$BoardPostCreateRequestCWProxy {
  const _$BoardPostCreateRequestCWProxyImpl(this._value);

  final BoardPostCreateRequest _value;

  @override
  BoardPostCreateRequest body(String body) => this(body: body);

  @override
  BoardPostCreateRequest replyToPostId(String? replyToPostId) =>
      this(replyToPostId: replyToPostId);

  @override
  BoardPostCreateRequest mentions(List<String>? mentions) =>
      this(mentions: mentions);

  @override
  BoardPostCreateRequest attachmentIds(List<String>? attachmentIds) =>
      this(attachmentIds: attachmentIds);

  @override
  BoardPostCreateRequest data(Map<String, Object?>? data) => this(data: data);

  @override
  BoardPostCreateRequest asBotId(String? asBotId) => this(asBotId: asBotId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPostCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPostCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPostCreateRequest call({
    Object? body = const $CopyWithPlaceholder(),
    Object? replyToPostId = const $CopyWithPlaceholder(),
    Object? mentions = const $CopyWithPlaceholder(),
    Object? attachmentIds = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
    Object? asBotId = const $CopyWithPlaceholder(),
  }) {
    return BoardPostCreateRequest(
      body: body == const $CopyWithPlaceholder()
          ? _value.body
          // ignore: cast_nullable_to_non_nullable
          : body as String,
      replyToPostId: replyToPostId == const $CopyWithPlaceholder()
          ? _value.replyToPostId
          // ignore: cast_nullable_to_non_nullable
          : replyToPostId as String?,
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
      asBotId: asBotId == const $CopyWithPlaceholder()
          ? _value.asBotId
          // ignore: cast_nullable_to_non_nullable
          : asBotId as String?,
    );
  }
}

extension $BoardPostCreateRequestCopyWith on BoardPostCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardPostCreateRequest.copyWith(...)` or like so:`instanceOfBoardPostCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardPostCreateRequestCWProxy get copyWith =>
      _$BoardPostCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardPostCreateRequest _$BoardPostCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BoardPostCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['body']);
    final val = BoardPostCreateRequest(
      body: $checkedConvert('body', (v) => v as String),
      replyToPostId: $checkedConvert('reply_to_post_id', (v) => v as String?),
      mentions: $checkedConvert(
        'mentions',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      attachmentIds: $checkedConvert(
        'attachment_ids',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      data: $checkedConvert('data', (v) => v as Map<String, dynamic>?),
      asBotId: $checkedConvert('as_bot_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'replyToPostId': 'reply_to_post_id',
    'attachmentIds': 'attachment_ids',
    'asBotId': 'as_bot_id',
  },
);

Map<String, dynamic> _$BoardPostCreateRequestToJson(
  BoardPostCreateRequest instance,
) => <String, dynamic>{
  'body': instance.body,
  'reply_to_post_id': ?instance.replyToPostId,
  'mentions': ?instance.mentions,
  'attachment_ids': ?instance.attachmentIds,
  'data': ?instance.data,
  'as_bot_id': ?instance.asBotId,
};
