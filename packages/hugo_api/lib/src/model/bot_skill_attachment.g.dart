// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_skill_attachment.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotSkillAttachmentCWProxy {
  BotSkillAttachment botId(String? botId);

  BotSkillAttachment skillId(String? skillId);

  BotSkillAttachment attached(bool? attached);

  BotSkillAttachment grantId(String? grantId);

  BotSkillAttachment createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotSkillAttachment(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotSkillAttachment(...).copyWith(id: 12, name: "My name")
  /// ````
  BotSkillAttachment call({
    String? botId,
    String? skillId,
    bool? attached,
    String? grantId,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotSkillAttachment.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotSkillAttachment.copyWith.fieldName(...)`
class _$BotSkillAttachmentCWProxyImpl implements _$BotSkillAttachmentCWProxy {
  const _$BotSkillAttachmentCWProxyImpl(this._value);

  final BotSkillAttachment _value;

  @override
  BotSkillAttachment botId(String? botId) => this(botId: botId);

  @override
  BotSkillAttachment skillId(String? skillId) => this(skillId: skillId);

  @override
  BotSkillAttachment attached(bool? attached) => this(attached: attached);

  @override
  BotSkillAttachment grantId(String? grantId) => this(grantId: grantId);

  @override
  BotSkillAttachment createdAt(DateTime? createdAt) =>
      this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotSkillAttachment(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotSkillAttachment(...).copyWith(id: 12, name: "My name")
  /// ````
  BotSkillAttachment call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? skillId = const $CopyWithPlaceholder(),
    Object? attached = const $CopyWithPlaceholder(),
    Object? grantId = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return BotSkillAttachment(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      skillId: skillId == const $CopyWithPlaceholder()
          ? _value.skillId
          // ignore: cast_nullable_to_non_nullable
          : skillId as String?,
      attached: attached == const $CopyWithPlaceholder()
          ? _value.attached
          // ignore: cast_nullable_to_non_nullable
          : attached as bool?,
      grantId: grantId == const $CopyWithPlaceholder()
          ? _value.grantId
          // ignore: cast_nullable_to_non_nullable
          : grantId as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $BotSkillAttachmentCopyWith on BotSkillAttachment {
  /// Returns a callable class that can be used as follows: `instanceOfBotSkillAttachment.copyWith(...)` or like so:`instanceOfBotSkillAttachment.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotSkillAttachmentCWProxy get copyWith =>
      _$BotSkillAttachmentCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotSkillAttachment _$BotSkillAttachmentFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'BotSkillAttachment',
      json,
      ($checkedConvert) {
        final val = BotSkillAttachment(
          botId: $checkedConvert('bot_id', (v) => v as String?),
          skillId: $checkedConvert('skill_id', (v) => v as String?),
          attached: $checkedConvert('attached', (v) => v as bool?),
          grantId: $checkedConvert('grant_id', (v) => v as String?),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'skillId': 'skill_id',
        'grantId': 'grant_id',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$BotSkillAttachmentToJson(BotSkillAttachment instance) =>
    <String, dynamic>{
      'bot_id': ?instance.botId,
      'skill_id': ?instance.skillId,
      'attached': ?instance.attached,
      'grant_id': ?instance.grantId,
      'created_at': ?instance.createdAt?.toIso8601String(),
    };
