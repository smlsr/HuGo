// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'conversation.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ConversationCWProxy {
  Conversation id(String? id);

  Conversation botId(String? botId);

  Conversation channelId(String? channelId);

  Conversation kind(String? kind);

  Conversation title(String? title);

  Conversation parentId(String? parentId);

  Conversation activeSelection(Map<String, Object?>? activeSelection);

  Conversation createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Conversation(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Conversation(...).copyWith(id: 12, name: "My name")
  /// ````
  Conversation call({
    String? id,
    String? botId,
    String? channelId,
    String? kind,
    String? title,
    String? parentId,
    Map<String, Object?>? activeSelection,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfConversation.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfConversation.copyWith.fieldName(...)`
class _$ConversationCWProxyImpl implements _$ConversationCWProxy {
  const _$ConversationCWProxyImpl(this._value);

  final Conversation _value;

  @override
  Conversation id(String? id) => this(id: id);

  @override
  Conversation botId(String? botId) => this(botId: botId);

  @override
  Conversation channelId(String? channelId) => this(channelId: channelId);

  @override
  Conversation kind(String? kind) => this(kind: kind);

  @override
  Conversation title(String? title) => this(title: title);

  @override
  Conversation parentId(String? parentId) => this(parentId: parentId);

  @override
  Conversation activeSelection(Map<String, Object?>? activeSelection) =>
      this(activeSelection: activeSelection);

  @override
  Conversation createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Conversation(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Conversation(...).copyWith(id: 12, name: "My name")
  /// ````
  Conversation call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? channelId = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? parentId = const $CopyWithPlaceholder(),
    Object? activeSelection = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Conversation(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      channelId: channelId == const $CopyWithPlaceholder()
          ? _value.channelId
          // ignore: cast_nullable_to_non_nullable
          : channelId as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String?,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String?,
      parentId: parentId == const $CopyWithPlaceholder()
          ? _value.parentId
          // ignore: cast_nullable_to_non_nullable
          : parentId as String?,
      activeSelection: activeSelection == const $CopyWithPlaceholder()
          ? _value.activeSelection
          // ignore: cast_nullable_to_non_nullable
          : activeSelection as Map<String, Object?>?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $ConversationCopyWith on Conversation {
  /// Returns a callable class that can be used as follows: `instanceOfConversation.copyWith(...)` or like so:`instanceOfConversation.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ConversationCWProxy get copyWith => _$ConversationCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Conversation _$ConversationFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'Conversation',
      json,
      ($checkedConvert) {
        final val = Conversation(
          id: $checkedConvert('id', (v) => v as String?),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          channelId: $checkedConvert('channel_id', (v) => v as String?),
          kind: $checkedConvert('kind', (v) => v as String?),
          title: $checkedConvert('title', (v) => v as String?),
          parentId: $checkedConvert('parent_id', (v) => v as String?),
          activeSelection: $checkedConvert(
            'active_selection',
            (v) => v as Map<String, dynamic>?,
          ),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'channelId': 'channel_id',
        'parentId': 'parent_id',
        'activeSelection': 'active_selection',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$ConversationToJson(Conversation instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'bot_id': ?instance.botId,
      'channel_id': ?instance.channelId,
      'kind': ?instance.kind,
      'title': ?instance.title,
      'parent_id': ?instance.parentId,
      'active_selection': ?instance.activeSelection,
      'created_at': ?instance.createdAt?.toIso8601String(),
    };
