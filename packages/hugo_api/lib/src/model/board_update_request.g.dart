// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardUpdateRequestCWProxy {
  BoardUpdateRequest name(String? name);

  BoardUpdateRequest description(String? description);

  BoardUpdateRequest visibility(BoardVisibility? visibility);

  BoardUpdateRequest posting(BoardPosting? posting);

  BoardUpdateRequest botAccess(BoardBotAccess? botAccess);

  BoardUpdateRequest moderation(BoardModeration? moderation);

  BoardUpdateRequest guards(BoardGuards? guards);

  BoardUpdateRequest archived(bool? archived);

  BoardUpdateRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardUpdateRequest call({
    String? name,
    String? description,
    BoardVisibility? visibility,
    BoardPosting? posting,
    BoardBotAccess? botAccess,
    BoardModeration? moderation,
    BoardGuards? guards,
    bool? archived,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardUpdateRequest.copyWith.fieldName(...)`
class _$BoardUpdateRequestCWProxyImpl implements _$BoardUpdateRequestCWProxy {
  const _$BoardUpdateRequestCWProxyImpl(this._value);

  final BoardUpdateRequest _value;

  @override
  BoardUpdateRequest name(String? name) => this(name: name);

  @override
  BoardUpdateRequest description(String? description) =>
      this(description: description);

  @override
  BoardUpdateRequest visibility(BoardVisibility? visibility) =>
      this(visibility: visibility);

  @override
  BoardUpdateRequest posting(BoardPosting? posting) => this(posting: posting);

  @override
  BoardUpdateRequest botAccess(BoardBotAccess? botAccess) =>
      this(botAccess: botAccess);

  @override
  BoardUpdateRequest moderation(BoardModeration? moderation) =>
      this(moderation: moderation);

  @override
  BoardUpdateRequest guards(BoardGuards? guards) => this(guards: guards);

  @override
  BoardUpdateRequest archived(bool? archived) => this(archived: archived);

  @override
  BoardUpdateRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardUpdateRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? visibility = const $CopyWithPlaceholder(),
    Object? posting = const $CopyWithPlaceholder(),
    Object? botAccess = const $CopyWithPlaceholder(),
    Object? moderation = const $CopyWithPlaceholder(),
    Object? guards = const $CopyWithPlaceholder(),
    Object? archived = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return BoardUpdateRequest(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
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
      guards: guards == const $CopyWithPlaceholder()
          ? _value.guards
          // ignore: cast_nullable_to_non_nullable
          : guards as BoardGuards?,
      archived: archived == const $CopyWithPlaceholder()
          ? _value.archived
          // ignore: cast_nullable_to_non_nullable
          : archived as bool?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $BoardUpdateRequestCopyWith on BoardUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBoardUpdateRequest.copyWith(...)` or like so:`instanceOfBoardUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardUpdateRequestCWProxy get copyWith =>
      _$BoardUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardUpdateRequest _$BoardUpdateRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BoardUpdateRequest',
      json,
      ($checkedConvert) {
        final val = BoardUpdateRequest(
          name: $checkedConvert('name', (v) => v as String?),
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
          guards: $checkedConvert(
            'guards',
            (v) => v == null
                ? null
                : BoardGuards.fromJson(v as Map<String, dynamic>),
          ),
          archived: $checkedConvert('archived', (v) => v as bool?),
          expectedVersion: $checkedConvert(
            'expected_version',
            (v) => (v as num?)?.toInt(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botAccess': 'bot_access',
        'expectedVersion': 'expected_version',
      },
    );

Map<String, dynamic> _$BoardUpdateRequestToJson(BoardUpdateRequest instance) =>
    <String, dynamic>{
      'name': ?instance.name,
      'description': ?instance.description,
      'visibility': ?_$BoardVisibilityEnumMap[instance.visibility],
      'posting': ?_$BoardPostingEnumMap[instance.posting],
      'bot_access': ?_$BoardBotAccessEnumMap[instance.botAccess],
      'moderation': ?_$BoardModerationEnumMap[instance.moderation],
      'guards': ?instance.guards?.toJson(),
      'archived': ?instance.archived,
      'expected_version': ?instance.expectedVersion,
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
