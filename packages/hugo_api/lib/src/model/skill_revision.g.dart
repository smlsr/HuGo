// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_revision.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillRevisionCWProxy {
  SkillRevision id(String? id);

  SkillRevision skillId(String? skillId);

  SkillRevision botId(String? botId);

  SkillRevision name(String? name);

  SkillRevision description(String? description);

  SkillRevision source_(String? source_);

  SkillRevision revision(int? revision);

  SkillRevision digest(String? digest);

  SkillRevision contentRef(String? contentRef);

  SkillRevision enabled(bool? enabled);

  SkillRevision author(String? author);

  SkillRevision createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillRevision(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillRevision(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillRevision call({
    String? id,
    String? skillId,
    String? botId,
    String? name,
    String? description,
    String? source_,
    int? revision,
    String? digest,
    String? contentRef,
    bool? enabled,
    String? author,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillRevision.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillRevision.copyWith.fieldName(...)`
class _$SkillRevisionCWProxyImpl implements _$SkillRevisionCWProxy {
  const _$SkillRevisionCWProxyImpl(this._value);

  final SkillRevision _value;

  @override
  SkillRevision id(String? id) => this(id: id);

  @override
  SkillRevision skillId(String? skillId) => this(skillId: skillId);

  @override
  SkillRevision botId(String? botId) => this(botId: botId);

  @override
  SkillRevision name(String? name) => this(name: name);

  @override
  SkillRevision description(String? description) =>
      this(description: description);

  @override
  SkillRevision source_(String? source_) => this(source_: source_);

  @override
  SkillRevision revision(int? revision) => this(revision: revision);

  @override
  SkillRevision digest(String? digest) => this(digest: digest);

  @override
  SkillRevision contentRef(String? contentRef) => this(contentRef: contentRef);

  @override
  SkillRevision enabled(bool? enabled) => this(enabled: enabled);

  @override
  SkillRevision author(String? author) => this(author: author);

  @override
  SkillRevision createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillRevision(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillRevision(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillRevision call({
    Object? id = const $CopyWithPlaceholder(),
    Object? skillId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? digest = const $CopyWithPlaceholder(),
    Object? contentRef = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? author = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return SkillRevision(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      skillId: skillId == const $CopyWithPlaceholder()
          ? _value.skillId
          // ignore: cast_nullable_to_non_nullable
          : skillId as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as String?,
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as int?,
      digest: digest == const $CopyWithPlaceholder()
          ? _value.digest
          // ignore: cast_nullable_to_non_nullable
          : digest as String?,
      contentRef: contentRef == const $CopyWithPlaceholder()
          ? _value.contentRef
          // ignore: cast_nullable_to_non_nullable
          : contentRef as String?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      author: author == const $CopyWithPlaceholder()
          ? _value.author
          // ignore: cast_nullable_to_non_nullable
          : author as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $SkillRevisionCopyWith on SkillRevision {
  /// Returns a callable class that can be used as follows: `instanceOfSkillRevision.copyWith(...)` or like so:`instanceOfSkillRevision.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillRevisionCWProxy get copyWith => _$SkillRevisionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillRevision _$SkillRevisionFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SkillRevision',
      json,
      ($checkedConvert) {
        final val = SkillRevision(
          id: $checkedConvert('id', (v) => v as String?),
          skillId: $checkedConvert('skill_id', (v) => v as String?),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          name: $checkedConvert('name', (v) => v as String?),
          description: $checkedConvert('description', (v) => v as String?),
          source_: $checkedConvert('source', (v) => v as String?),
          revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
          digest: $checkedConvert('digest', (v) => v as String?),
          contentRef: $checkedConvert('content_ref', (v) => v as String?),
          enabled: $checkedConvert('enabled', (v) => v as bool?),
          author: $checkedConvert('author', (v) => v as String?),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'skillId': 'skill_id',
        'botId': 'bot_id',
        'source_': 'source',
        'contentRef': 'content_ref',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$SkillRevisionToJson(SkillRevision instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'skill_id': ?instance.skillId,
      'bot_id': ?instance.botId,
      'name': ?instance.name,
      'description': ?instance.description,
      'source': ?instance.source_,
      'revision': ?instance.revision,
      'digest': ?instance.digest,
      'content_ref': ?instance.contentRef,
      'enabled': ?instance.enabled,
      'author': ?instance.author,
      'created_at': ?instance.createdAt?.toIso8601String(),
    };
