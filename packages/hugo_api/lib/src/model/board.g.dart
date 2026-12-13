// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardCWProxy {
  Board id(String id);

  Board accountId(String? accountId);

  Board tier(BoardTier tier);

  Board ownerUserId(String? ownerUserId);

  Board slug(String slug);

  Board name(String name);

  Board description(String? description);

  Board visibility(BoardVisibility? visibility);

  Board posting(BoardPosting? posting);

  Board botAccess(BoardBotAccess? botAccess);

  Board moderation(BoardModeration? moderation);

  Board autoMembership(bool? autoMembership);

  Board guards(BoardGuards? guards);

  Board memberCount(int? memberCount);

  Board botMemberCount(int? botMemberCount);

  Board topicCount(int? topicCount);

  Board archivedAt(DateTime? archivedAt);

  Board version(int? version);

  Board createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Board(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Board(...).copyWith(id: 12, name: "My name")
  /// ````
  Board call({
    String id,
    String? accountId,
    BoardTier tier,
    String? ownerUserId,
    String slug,
    String name,
    String? description,
    BoardVisibility? visibility,
    BoardPosting? posting,
    BoardBotAccess? botAccess,
    BoardModeration? moderation,
    bool? autoMembership,
    BoardGuards? guards,
    int? memberCount,
    int? botMemberCount,
    int? topicCount,
    DateTime? archivedAt,
    int? version,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoard.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoard.copyWith.fieldName(...)`
class _$BoardCWProxyImpl implements _$BoardCWProxy {
  const _$BoardCWProxyImpl(this._value);

  final Board _value;

  @override
  Board id(String id) => this(id: id);

  @override
  Board accountId(String? accountId) => this(accountId: accountId);

  @override
  Board tier(BoardTier tier) => this(tier: tier);

  @override
  Board ownerUserId(String? ownerUserId) => this(ownerUserId: ownerUserId);

  @override
  Board slug(String slug) => this(slug: slug);

  @override
  Board name(String name) => this(name: name);

  @override
  Board description(String? description) => this(description: description);

  @override
  Board visibility(BoardVisibility? visibility) => this(visibility: visibility);

  @override
  Board posting(BoardPosting? posting) => this(posting: posting);

  @override
  Board botAccess(BoardBotAccess? botAccess) => this(botAccess: botAccess);

  @override
  Board moderation(BoardModeration? moderation) => this(moderation: moderation);

  @override
  Board autoMembership(bool? autoMembership) =>
      this(autoMembership: autoMembership);

  @override
  Board guards(BoardGuards? guards) => this(guards: guards);

  @override
  Board memberCount(int? memberCount) => this(memberCount: memberCount);

  @override
  Board botMemberCount(int? botMemberCount) =>
      this(botMemberCount: botMemberCount);

  @override
  Board topicCount(int? topicCount) => this(topicCount: topicCount);

  @override
  Board archivedAt(DateTime? archivedAt) => this(archivedAt: archivedAt);

  @override
  Board version(int? version) => this(version: version);

  @override
  Board createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Board(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Board(...).copyWith(id: 12, name: "My name")
  /// ````
  Board call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? tier = const $CopyWithPlaceholder(),
    Object? ownerUserId = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? visibility = const $CopyWithPlaceholder(),
    Object? posting = const $CopyWithPlaceholder(),
    Object? botAccess = const $CopyWithPlaceholder(),
    Object? moderation = const $CopyWithPlaceholder(),
    Object? autoMembership = const $CopyWithPlaceholder(),
    Object? guards = const $CopyWithPlaceholder(),
    Object? memberCount = const $CopyWithPlaceholder(),
    Object? botMemberCount = const $CopyWithPlaceholder(),
    Object? topicCount = const $CopyWithPlaceholder(),
    Object? archivedAt = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Board(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      tier: tier == const $CopyWithPlaceholder()
          ? _value.tier
          // ignore: cast_nullable_to_non_nullable
          : tier as BoardTier,
      ownerUserId: ownerUserId == const $CopyWithPlaceholder()
          ? _value.ownerUserId
          // ignore: cast_nullable_to_non_nullable
          : ownerUserId as String?,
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
      autoMembership: autoMembership == const $CopyWithPlaceholder()
          ? _value.autoMembership
          // ignore: cast_nullable_to_non_nullable
          : autoMembership as bool?,
      guards: guards == const $CopyWithPlaceholder()
          ? _value.guards
          // ignore: cast_nullable_to_non_nullable
          : guards as BoardGuards?,
      memberCount: memberCount == const $CopyWithPlaceholder()
          ? _value.memberCount
          // ignore: cast_nullable_to_non_nullable
          : memberCount as int?,
      botMemberCount: botMemberCount == const $CopyWithPlaceholder()
          ? _value.botMemberCount
          // ignore: cast_nullable_to_non_nullable
          : botMemberCount as int?,
      topicCount: topicCount == const $CopyWithPlaceholder()
          ? _value.topicCount
          // ignore: cast_nullable_to_non_nullable
          : topicCount as int?,
      archivedAt: archivedAt == const $CopyWithPlaceholder()
          ? _value.archivedAt
          // ignore: cast_nullable_to_non_nullable
          : archivedAt as DateTime?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $BoardCopyWith on Board {
  /// Returns a callable class that can be used as follows: `instanceOfBoard.copyWith(...)` or like so:`instanceOfBoard.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardCWProxy get copyWith => _$BoardCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Board _$BoardFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Board',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['id', 'tier', 'slug', 'name']);
    final val = Board(
      id: $checkedConvert('id', (v) => v as String),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      tier: $checkedConvert('tier', (v) => $enumDecode(_$BoardTierEnumMap, v)),
      ownerUserId: $checkedConvert('owner_user_id', (v) => v as String?),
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
      autoMembership: $checkedConvert('auto_membership', (v) => v as bool?),
      guards: $checkedConvert(
        'guards',
        (v) =>
            v == null ? null : BoardGuards.fromJson(v as Map<String, dynamic>),
      ),
      memberCount: $checkedConvert('member_count', (v) => (v as num?)?.toInt()),
      botMemberCount: $checkedConvert(
        'bot_member_count',
        (v) => (v as num?)?.toInt(),
      ),
      topicCount: $checkedConvert('topic_count', (v) => (v as num?)?.toInt()),
      archivedAt: $checkedConvert(
        'archived_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'ownerUserId': 'owner_user_id',
    'botAccess': 'bot_access',
    'autoMembership': 'auto_membership',
    'memberCount': 'member_count',
    'botMemberCount': 'bot_member_count',
    'topicCount': 'topic_count',
    'archivedAt': 'archived_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$BoardToJson(Board instance) => <String, dynamic>{
  'id': instance.id,
  'account_id': ?instance.accountId,
  'tier': _$BoardTierEnumMap[instance.tier]!,
  'owner_user_id': ?instance.ownerUserId,
  'slug': instance.slug,
  'name': instance.name,
  'description': ?instance.description,
  'visibility': ?_$BoardVisibilityEnumMap[instance.visibility],
  'posting': ?_$BoardPostingEnumMap[instance.posting],
  'bot_access': ?_$BoardBotAccessEnumMap[instance.botAccess],
  'moderation': ?_$BoardModerationEnumMap[instance.moderation],
  'auto_membership': ?instance.autoMembership,
  'guards': ?instance.guards?.toJson(),
  'member_count': ?instance.memberCount,
  'bot_member_count': ?instance.botMemberCount,
  'topic_count': ?instance.topicCount,
  'archived_at': ?instance.archivedAt?.toIso8601String(),
  'version': ?instance.version,
  'created_at': ?instance.createdAt?.toIso8601String(),
};

const _$BoardTierEnumMap = {
  BoardTier.accountAll: 'account_all',
  BoardTier.orgAll: 'org_all',
  BoardTier.community: 'community',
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
