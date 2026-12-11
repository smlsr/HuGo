// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillCWProxy {
  Skill id(String? id);

  Skill botId(String? botId);

  Skill name(String? name);

  Skill description(String? description);

  Skill source_(String? source_);

  Skill revision(int? revision);

  Skill digest(String? digest);

  Skill contentRef(String? contentRef);

  Skill enabled(bool? enabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Skill(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Skill(...).copyWith(id: 12, name: "My name")
  /// ````
  Skill call({
    String? id,
    String? botId,
    String? name,
    String? description,
    String? source_,
    int? revision,
    String? digest,
    String? contentRef,
    bool? enabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkill.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkill.copyWith.fieldName(...)`
class _$SkillCWProxyImpl implements _$SkillCWProxy {
  const _$SkillCWProxyImpl(this._value);

  final Skill _value;

  @override
  Skill id(String? id) => this(id: id);

  @override
  Skill botId(String? botId) => this(botId: botId);

  @override
  Skill name(String? name) => this(name: name);

  @override
  Skill description(String? description) => this(description: description);

  @override
  Skill source_(String? source_) => this(source_: source_);

  @override
  Skill revision(int? revision) => this(revision: revision);

  @override
  Skill digest(String? digest) => this(digest: digest);

  @override
  Skill contentRef(String? contentRef) => this(contentRef: contentRef);

  @override
  Skill enabled(bool? enabled) => this(enabled: enabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Skill(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Skill(...).copyWith(id: 12, name: "My name")
  /// ````
  Skill call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? digest = const $CopyWithPlaceholder(),
    Object? contentRef = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
  }) {
    return Skill(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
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
    );
  }
}

extension $SkillCopyWith on Skill {
  /// Returns a callable class that can be used as follows: `instanceOfSkill.copyWith(...)` or like so:`instanceOfSkill.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillCWProxy get copyWith => _$SkillCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Skill _$SkillFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Skill',
  json,
  ($checkedConvert) {
    final val = Skill(
      id: $checkedConvert('id', (v) => v as String?),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      description: $checkedConvert('description', (v) => v as String?),
      source_: $checkedConvert('source', (v) => v as String?),
      revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
      digest: $checkedConvert('digest', (v) => v as String?),
      contentRef: $checkedConvert('content_ref', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'source_': 'source',
    'contentRef': 'content_ref',
  },
);

Map<String, dynamic> _$SkillToJson(Skill instance) => <String, dynamic>{
  'id': ?instance.id,
  'bot_id': ?instance.botId,
  'name': ?instance.name,
  'description': ?instance.description,
  'source': ?instance.source_,
  'revision': ?instance.revision,
  'digest': ?instance.digest,
  'content_ref': ?instance.contentRef,
  'enabled': ?instance.enabled,
};
