// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_prerequisite.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcasePrerequisiteCWProxy {
  ShowcasePrerequisite kind(ShowcasePrerequisiteKindEnum kind);

  ShowcasePrerequisite ref(String ref);

  ShowcasePrerequisite note(String note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePrerequisite(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePrerequisite(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePrerequisite call({
    ShowcasePrerequisiteKindEnum kind,
    String ref,
    String note,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcasePrerequisite.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcasePrerequisite.copyWith.fieldName(...)`
class _$ShowcasePrerequisiteCWProxyImpl
    implements _$ShowcasePrerequisiteCWProxy {
  const _$ShowcasePrerequisiteCWProxyImpl(this._value);

  final ShowcasePrerequisite _value;

  @override
  ShowcasePrerequisite kind(ShowcasePrerequisiteKindEnum kind) =>
      this(kind: kind);

  @override
  ShowcasePrerequisite ref(String ref) => this(ref: ref);

  @override
  ShowcasePrerequisite note(String note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePrerequisite(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePrerequisite(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePrerequisite call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? ref = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
  }) {
    return ShowcasePrerequisite(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as ShowcasePrerequisiteKindEnum,
      ref: ref == const $CopyWithPlaceholder()
          ? _value.ref
          // ignore: cast_nullable_to_non_nullable
          : ref as String,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String,
    );
  }
}

extension $ShowcasePrerequisiteCopyWith on ShowcasePrerequisite {
  /// Returns a callable class that can be used as follows: `instanceOfShowcasePrerequisite.copyWith(...)` or like so:`instanceOfShowcasePrerequisite.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcasePrerequisiteCWProxy get copyWith =>
      _$ShowcasePrerequisiteCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcasePrerequisite _$ShowcasePrerequisiteFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ShowcasePrerequisite', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['kind', 'ref', 'note']);
  final val = ShowcasePrerequisite(
    kind: $checkedConvert(
      'kind',
      (v) => $enumDecode(_$ShowcasePrerequisiteKindEnumEnumMap, v),
    ),
    ref: $checkedConvert('ref', (v) => v as String),
    note: $checkedConvert('note', (v) => v as String),
  );
  return val;
});

Map<String, dynamic> _$ShowcasePrerequisiteToJson(
  ShowcasePrerequisite instance,
) => <String, dynamic>{
  'kind': _$ShowcasePrerequisiteKindEnumEnumMap[instance.kind]!,
  'ref': instance.ref,
  'note': instance.note,
};

const _$ShowcasePrerequisiteKindEnumEnumMap = {
  ShowcasePrerequisiteKindEnum.integration: 'integration',
  ShowcasePrerequisiteKindEnum.credential: 'credential',
  ShowcasePrerequisiteKindEnum.skill: 'skill',
  ShowcasePrerequisiteKindEnum.plugin: 'plugin',
  ShowcasePrerequisiteKindEnum.model: 'model',
  ShowcasePrerequisiteKindEnum.workspace: 'workspace',
};
