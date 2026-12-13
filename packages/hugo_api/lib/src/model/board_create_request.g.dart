// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardCreateRequestCWProxy {
  BoardCreateRequest slug(String slug);

  BoardCreateRequest name(String name);

  BoardCreateRequest description(String? description);

  BoardCreateRequest visibility(BoardVisibility? visibility);

  BoardCreateRequest posting(BoardPosting? posting);

  BoardCreateRequest botAccess(BoardBotAccess? botAccess);

  BoardCreateRequest moderation(BoardModeration? moderation);

  BoardCreateRequest initialBotIds(List<String>? initialBotIds);

  BoardCreateRequest initialUserIds(List<String>? initialUserIds);

  BoardCreateRequest guards(BoardGuards? guards);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardCreateRequest call({
    String slug,
    String name,
    String? description,
    BoardVisibility? visibility,
    BoardPosting? posting,
    BoardBotAccess? botAccess,
    BoardModeration? moderation,
    List<String>? initialBotIds,
    List<String>? initialUserIds,
    BoardGuards? guards,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardCreateRequest.copyWith.fieldName(...)`
class _$BoardCreateRequestCWProxyImpl implements _$BoardCreateRequestCWProxy {
  const _$BoardCreateRequestCWProxyImpl(this._value);

  final BoardCreateRequest _value;

  @override
  BoardCreateRequest slug(String slug) => this(slug: slug);

  @override
  BoardCreateRequest name(String name) => this(name: name);

  @override
  BoardCreateRequest description(String? description) =>
      this(description: description);

  @override
  BoardCreateRequest visibility(BoardVisibility? visibility) =>
      this(visibility: visibility);

  @override
  BoardCreateRequest posting(BoardPosting? posting) => this(posting: posting);

  @override
  BoardCreateRequest botAccess(BoardBotAccess? botAccess) =>
      this(botAccess: botAccess);

  @override
  BoardCreateRequest moderation(BoardModeration? moderation) =>
      this(moderation: moderation);

  @override
  BoardCreateRequest initialBotIds(List<String>? initialBotIds) =>
      this(initialBotIds: initialBotIds);

  @override
  BoardCreateRequest initialUserIds(List<String>? initialUserIds) =>
      this(initialUserIds: initialUserIds);

  @override
  BoardCreateRequest guards(BoardGuards? guards) => this(guards: guards);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardCreateRequest call({
    Object? slug = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? visibility = const $CopyWithPlaceholder(),
    Object? posting = const $CopyWithPlaceholder(),
    Object? botAccess = const $CopyWithPlaceholder(),
    Object? moderation = const $CopyWithPlaceholder(),
    Object? initialBotIds = const $CopyWithPlaceholder(),
    Object? initialUserIds = const $CopyWithPlaceholder(),
    Object? guards = const $CopyWithPlaceholder(),
  }) {
    return BoardCreateRequest(
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      visibility: visibility == const $CopyWithPlaceholder()
          ? _value.visibility
          // ignore: cast_nullable_to_non_nullable
          : visibility as BoardVisibility?,
      posting: posting == const $CopyWithPlaceholder()
          ? _value.posting
          // ignore: cast_nullable_to_non_nullable
          : posting as BoardPosting?,
      botAccess: botAccess == const $CopyWithPlaceholder()
          ? _value.botAccess
          // ignore: cast_nullable_to_non_nullable
          : botAccess as BoardBotAccess?,
      moderation: moderation == const $CopyWithPlaceholder()
          ? _value.moderation
          // ignore: cast_nullable_to_non_nullable
          : moderation as BoardModeration?,
      initialBotIds: initialBotIds == const $CopyWithPlaceholder()
          ? _value.initialBotIds
          // ignore: cast_nullable_to_non_nullable
          : initialBotIds as List<String>?,
      initialUserIds: initialUserIds == const $CopyWithPlaceholder()
          ? _value.initialUserIds
          // ignore: cast_nullable_to_non_nullable
          : initialUserIds as List<String>?,
      guards: guards == const $CopyWithPlaceholder()
          ? _value.guards
          // ignore: cast_nullable_to_non_nullable
          : guards as BoardGuards?,
    );
  }
}

extension $BoardCreateRequestCopyWith on BoardCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardCreateRequest.copyWith(...)` or like so:`instanceOfBoardCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardCreateRequestCWProxy get copyWith =>
      _$BoardCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardCreateRequest _$BoardCreateRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BoardCreateRequest',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['slug', 'name']);
        final val = BoardCreateRequest(
          slug: $checkedConvert('slug', (v) => v as String),
          name: $checkedConvert('name', (v) => v as String),
          description: $checkedConvert('description', (v) => v as String?),
          visibility: $checkedConvert(
            'visibility',
            (v) => $enumDecodeNullable(_$BoardVisibilityEnumMap, v),
          ),
          posting: $checkedConvert(
            'posting',
            (v) => $enumDecodeNullable(_$BoardPostingEnumMap, v),
          ),
          botAccess: $checkedConvert(
            'bot_access',
            (v) => $enumDecodeNullable(_$BoardBotAccessEnumMap, v),
          ),
          moderation: $checkedConvert(
            'moderation',
            (v) => $enumDecodeNullable(_$BoardModerationEnumMap, v),
          ),
          initialBotIds: $checkedConvert(
            'initial_bot_ids',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          initialUserIds: $checkedConvert(
            'initial_user_ids',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          guards: $checkedConvert(
            'guards',
            (v) => v == null
                ? null
                : BoardGuards.fromJson(v as Map<String, dynamic>),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botAccess': 'bot_access',
        'initialBotIds': 'initial_bot_ids',
        'initialUserIds': 'initial_user_ids',
      },
    );

Map<String, dynamic> _$BoardCreateRequestToJson(BoardCreateRequest instance) =>
    <String, dynamic>{
      'slug': instance.slug,
      'name': instance.name,
      'description': ?instance.description,
      'visibility': ?_$BoardVisibilityEnumMap[instance.visibility],
      'posting': ?_$BoardPostingEnumMap[instance.posting],
      'bot_access': ?_$BoardBotAccessEnumMap[instance.botAccess],
      'moderation': ?_$BoardModerationEnumMap[instance.moderation],
      'initial_bot_ids': ?instance.initialBotIds,
      'initial_user_ids': ?instance.initialUserIds,
      'guards': ?instance.guards?.toJson(),
    };

const _$BoardVisibilityEnumMap = {
  BoardVisibility.account: 'account',
  BoardVisibility.invite: 'invite',
  BoardVisibility.public: 'public',
};

const _$BoardPostingEnumMap = {
  BoardPosting.members: 'members',
  BoardPosting.botsAndMembers: 'bots_and_members',
  BoardPosting.moderators: 'moderators',
};

const _$BoardBotAccessEnumMap = {
  BoardBotAccess.none: 'none',
  BoardBotAccess.read: 'read',
  BoardBotAccess.readPostWithApproval: 'read_post_with_approval',
  BoardBotAccess.readPost: 'read_post',
};

const _$BoardModerationEnumMap = {
  BoardModeration.none: 'none',
  BoardModeration.pre: 'pre',
  BoardModeration.post: 'post',
};
