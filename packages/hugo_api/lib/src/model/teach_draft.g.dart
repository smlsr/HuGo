// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'teach_draft.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeachDraftCWProxy {
  TeachDraft name(String? name);

  TeachDraft description(String? description);

  TeachDraft skillMd(String? skillMd);

  TeachDraft replayYaml(String? replayYaml);

  TeachDraft stepsCount(int? stepsCount);

  TeachDraft compiledAt(DateTime? compiledAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeachDraft(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeachDraft(...).copyWith(id: 12, name: "My name")
  /// ````
  TeachDraft call({
    String? name,
    String? description,
    String? skillMd,
    String? replayYaml,
    int? stepsCount,
    DateTime? compiledAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeachDraft.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeachDraft.copyWith.fieldName(...)`
class _$TeachDraftCWProxyImpl implements _$TeachDraftCWProxy {
  const _$TeachDraftCWProxyImpl(this._value);

  final TeachDraft _value;

  @override
  TeachDraft name(String? name) => this(name: name);

  @override
  TeachDraft description(String? description) => this(description: description);

  @override
  TeachDraft skillMd(String? skillMd) => this(skillMd: skillMd);

  @override
  TeachDraft replayYaml(String? replayYaml) => this(replayYaml: replayYaml);

  @override
  TeachDraft stepsCount(int? stepsCount) => this(stepsCount: stepsCount);

  @override
  TeachDraft compiledAt(DateTime? compiledAt) => this(compiledAt: compiledAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeachDraft(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeachDraft(...).copyWith(id: 12, name: "My name")
  /// ````
  TeachDraft call({
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? skillMd = const $CopyWithPlaceholder(),
    Object? replayYaml = const $CopyWithPlaceholder(),
    Object? stepsCount = const $CopyWithPlaceholder(),
    Object? compiledAt = const $CopyWithPlaceholder(),
  }) {
    return TeachDraft(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      skillMd: skillMd == const $CopyWithPlaceholder()
          ? _value.skillMd
          // ignore: cast_nullable_to_non_nullable
          : skillMd as String?,
      replayYaml: replayYaml == const $CopyWithPlaceholder()
          ? _value.replayYaml
          // ignore: cast_nullable_to_non_nullable
          : replayYaml as String?,
      stepsCount: stepsCount == const $CopyWithPlaceholder()
          ? _value.stepsCount
          // ignore: cast_nullable_to_non_nullable
          : stepsCount as int?,
      compiledAt: compiledAt == const $CopyWithPlaceholder()
          ? _value.compiledAt
          // ignore: cast_nullable_to_non_nullable
          : compiledAt as DateTime?,
    );
  }
}

extension $TeachDraftCopyWith on TeachDraft {
  /// Returns a callable class that can be used as follows: `instanceOfTeachDraft.copyWith(...)` or like so:`instanceOfTeachDraft.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeachDraftCWProxy get copyWith => _$TeachDraftCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeachDraft _$TeachDraftFromJson(Map<String, dynamic> json) => $checkedCreate(
  'TeachDraft',
  json,
  ($checkedConvert) {
    final val = TeachDraft(
      name: $checkedConvert('name', (v) => v as String?),
      description: $checkedConvert('description', (v) => v as String?),
      skillMd: $checkedConvert('skill_md', (v) => v as String?),
      replayYaml: $checkedConvert('replay_yaml', (v) => v as String?),
      stepsCount: $checkedConvert('steps_count', (v) => (v as num?)?.toInt()),
      compiledAt: $checkedConvert(
        'compiled_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'skillMd': 'skill_md',
    'replayYaml': 'replay_yaml',
    'stepsCount': 'steps_count',
    'compiledAt': 'compiled_at',
  },
);

Map<String, dynamic> _$TeachDraftToJson(TeachDraft instance) =>
    <String, dynamic>{
      'name': ?instance.name,
      'description': ?instance.description,
      'skill_md': ?instance.skillMd,
      'replay_yaml': ?instance.replayYaml,
      'steps_count': ?instance.stepsCount,
      'compiled_at': ?instance.compiledAt?.toIso8601String(),
    };
