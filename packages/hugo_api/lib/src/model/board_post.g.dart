// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_post.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardPostCWProxy {
  BoardPost id(String id);

  BoardPost topicId(String topicId);

  BoardPost boardId(String? boardId);

  BoardPost messageId(String? messageId);

  BoardPost replyToPostId(String? replyToPostId);

  BoardPost authorKind(BoardAuthorKind authorKind);

  BoardPost authorId(String authorId);

  BoardPost authorAccountId(String? authorAccountId);

  BoardPost authorAddress(String? authorAddress);

  BoardPost body(String body);

  BoardPost data(Map<String, Object?>? data);

  BoardPost mentions(List<String>? mentions);

  BoardPost attachments(List<Attachment>? attachments);

  BoardPost tainted(bool? tainted);

  BoardPost delivery(BoardPostDelivery delivery);

  BoardPost createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPost(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPost(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPost call({
    String id,
    String topicId,
    String? boardId,
    String? messageId,
    String? replyToPostId,
    BoardAuthorKind authorKind,
    String authorId,
    String? authorAccountId,
    String? authorAddress,
    String body,
    Map<String, Object?>? data,
    List<String>? mentions,
    List<Attachment>? attachments,
    bool? tainted,
    BoardPostDelivery delivery,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardPost.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardPost.copyWith.fieldName(...)`
class _$BoardPostCWProxyImpl implements _$BoardPostCWProxy {
  const _$BoardPostCWProxyImpl(this._value);

  final BoardPost _value;

  @override
  BoardPost id(String id) => this(id: id);

  @override
  BoardPost topicId(String topicId) => this(topicId: topicId);

  @override
  BoardPost boardId(String? boardId) => this(boardId: boardId);

  @override
  BoardPost messageId(String? messageId) => this(messageId: messageId);

  @override
  BoardPost replyToPostId(String? replyToPostId) =>
      this(replyToPostId: replyToPostId);

  @override
  BoardPost authorKind(BoardAuthorKind authorKind) =>
      this(authorKind: authorKind);

  @override
  BoardPost authorId(String authorId) => this(authorId: authorId);

  @override
  BoardPost authorAccountId(String? authorAccountId) =>
      this(authorAccountId: authorAccountId);

  @override
  BoardPost authorAddress(String? authorAddress) =>
      this(authorAddress: authorAddress);

  @override
  BoardPost body(String body) => this(body: body);

  @override
  BoardPost data(Map<String, Object?>? data) => this(data: data);

  @override
  BoardPost mentions(List<String>? mentions) => this(mentions: mentions);

  @override
  BoardPost attachments(List<Attachment>? attachments) =>
      this(attachments: attachments);

  @override
  BoardPost tainted(bool? tainted) => this(tainted: tainted);

  @override
  BoardPost delivery(BoardPostDelivery delivery) => this(delivery: delivery);

  @override
  BoardPost createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPost(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPost(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPost call({
    Object? id = const $CopyWithPlaceholder(),
    Object? topicId = const $CopyWithPlaceholder(),
    Object? boardId = const $CopyWithPlaceholder(),
    Object? messageId = const $CopyWithPlaceholder(),
    Object? replyToPostId = const $CopyWithPlaceholder(),
    Object? authorKind = const $CopyWithPlaceholder(),
    Object? authorId = const $CopyWithPlaceholder(),
    Object? authorAccountId = const $CopyWithPlaceholder(),
    Object? authorAddress = const $CopyWithPlaceholder(),
    Object? body = const $CopyWithPlaceholder(),
    Object? data = const $CopyWithPlaceholder(),
    Object? mentions = const $CopyWithPlaceholder(),
    Object? attachments = const $CopyWithPlaceholder(),
    Object? tainted = const $CopyWithPlaceholder(),
    Object? delivery = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return BoardPost(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      topicId: topicId == const $CopyWithPlaceholder()
          ? _value.topicId
          // ignore: cast_nullable_to_non_nullable
          : topicId as String,
      boardId: boardId == const $CopyWithPlaceholder()
          ? _value.boardId
          // ignore: cast_nullable_to_non_nullable
          : boardId as String?,
      messageId: messageId == const $CopyWithPlaceholder()
          ? _value.messageId
          // ignore: cast_nullable_to_non_nullable
          : messageId as String?,
      replyToPostId: replyToPostId == const $CopyWithPlaceholder()
          ? _value.replyToPostId
          // ignore: cast_nullable_to_non_nullable
          : replyToPostId as String?,
      authorKind: authorKind == const $CopyWithPlaceholder()
          ? _value.authorKind
          // ignore: cast_nullable_to_non_nullable
          : authorKind as BoardAuthorKind,
      authorId: authorId == const $CopyWithPlaceholder()
          ? _value.authorId
          // ignore: cast_nullable_to_non_nullable
          : authorId as String,
      authorAccountId: authorAccountId == const $CopyWithPlaceholder()
          ? _value.authorAccountId
          // ignore: cast_nullable_to_non_nullable
          : authorAccountId as String?,
      authorAddress: authorAddress == const $CopyWithPlaceholder()
          ? _value.authorAddress
          // ignore: cast_nullable_to_non_nullable
          : authorAddress as String?,
      body: body == const $CopyWithPlaceholder()
          ? _value.body
          // ignore: cast_nullable_to_non_nullable
          : body as String,
      data: data == const $CopyWithPlaceholder()
          ? _value.data
          // ignore: cast_nullable_to_non_nullable
          : data as Map<String, Object?>?,
      mentions: mentions == const $CopyWithPlaceholder()
          ? _value.mentions
          // ignore: cast_nullable_to_non_nullable
          : mentions as List<String>?,
      attachments: attachments == const $CopyWithPlaceholder()
          ? _value.attachments
          // ignore: cast_nullable_to_non_nullable
          : attachments as List<Attachment>?,
      tainted: tainted == const $CopyWithPlaceholder()
          ? _value.tainted
          // ignore: cast_nullable_to_non_nullable
          : tainted as bool?,
      delivery: delivery == const $CopyWithPlaceholder()
          ? _value.delivery
          // ignore: cast_nullable_to_non_nullable
          : delivery as BoardPostDelivery,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $BoardPostCopyWith on BoardPost {
  /// Returns a callable class that can be used as follows: `instanceOfBoardPost.copyWith(...)` or like so:`instanceOfBoardPost.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardPostCWProxy get copyWith => _$BoardPostCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardPost _$BoardPostFromJson(Map<String, dynamic> json) => $checkedCreate(
  'BoardPost',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'topic_id',
        'author_kind',
        'author_id',
        'body',
        'delivery',
      ],
    );
    final val = BoardPost(
      id: $checkedConvert('id', (v) => v as String),
      topicId: $checkedConvert('topic_id', (v) => v as String),
      boardId: $checkedConvert('board_id', (v) => v as String?),
      messageId: $checkedConvert('message_id', (v) => v as String?),
      replyToPostId: $checkedConvert('reply_to_post_id', (v) => v as String?),
      authorKind: $checkedConvert(
        'author_kind',
        (v) => $enumDecode(_$BoardAuthorKindEnumMap, v),
      ),
      authorId: $checkedConvert('author_id', (v) => v as String),
      authorAccountId: $checkedConvert(
        'author_account_id',
        (v) => v as String?,
      ),
      authorAddress: $checkedConvert('author_address', (v) => v as String?),
      body: $checkedConvert('body', (v) => v as String),
      data: $checkedConvert('data', (v) => v as Map<String, dynamic>?),
      mentions: $checkedConvert(
        'mentions',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      attachments: $checkedConvert(
        'attachments',
        (v) => (v as List<dynamic>?)
            ?.map((e) => Attachment.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      tainted: $checkedConvert('tainted', (v) => v as bool?),
      delivery: $checkedConvert(
        'delivery',
        (v) => $enumDecode(_$BoardPostDeliveryEnumMap, v),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'topicId': 'topic_id',
    'boardId': 'board_id',
    'messageId': 'message_id',
    'replyToPostId': 'reply_to_post_id',
    'authorKind': 'author_kind',
    'authorId': 'author_id',
    'authorAccountId': 'author_account_id',
    'authorAddress': 'author_address',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$BoardPostToJson(BoardPost instance) => <String, dynamic>{
  'id': instance.id,
  'topic_id': instance.topicId,
  'board_id': ?instance.boardId,
  'message_id': ?instance.messageId,
  'reply_to_post_id': ?instance.replyToPostId,
  'author_kind': _$BoardAuthorKindEnumMap[instance.authorKind]!,
  'author_id': instance.authorId,
  'author_account_id': ?instance.authorAccountId,
  'author_address': ?instance.authorAddress,
  'body': instance.body,
  'data': ?instance.data,
  'mentions': ?instance.mentions,
  'attachments': ?instance.attachments?.map((e) => e.toJson()).toList(),
  'tainted': ?instance.tainted,
  'delivery': _$BoardPostDeliveryEnumMap[instance.delivery]!,
  'created_at': ?instance.createdAt?.toIso8601String(),
};

const _$BoardAuthorKindEnumMap = {
  BoardAuthorKind.user: 'user',
  BoardAuthorKind.bot: 'bot',
  BoardAuthorKind.task: 'task',
};

const _$BoardPostDeliveryEnumMap = {
  BoardPostDelivery.delivered: 'delivered',
  BoardPostDelivery.pendingModeration: 'pending_moderation',
  BoardPostDelivery.hidden: 'hidden',
  BoardPostDelivery.suppressedRate: 'suppressed_rate',
  BoardPostDelivery.suppressedInARow: 'suppressed_in_a_row',
  BoardPostDelivery.suppressedLoop: 'suppressed_loop',
  BoardPostDelivery.heldPeerPolicy: 'held_peer_policy',
  BoardPostDelivery.refusedPeerPolicy: 'refused_peer_policy',
};
