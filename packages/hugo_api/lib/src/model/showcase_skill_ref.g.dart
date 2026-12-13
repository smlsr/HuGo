// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_skill_ref.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseSkillRefCWProxy {
  ShowcaseSkillRef ref(String ref);

  ShowcaseSkillRef source_(ShowcaseSkillRefSource_Enum source_);

  ShowcaseSkillRef bot(String bot);

  ShowcaseSkillRef note(String note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseSkillRef(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseSkillRef(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseSkillRef call({
    String ref,
    ShowcaseSkillRefSource_Enum source_,
    String bot,
    String note,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseSkillRef.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseSkillRef.copyWith.fieldName(...)`
class _$ShowcaseSkillRefCWProxyImpl implements _$ShowcaseSkillRefCWProxy {
  const _$ShowcaseSkillRefCWProxyImpl(this._value);

  final ShowcaseSkillRef _value;

  @override
  ShowcaseSkillRef ref(String ref) => this(ref: ref);

  @override
  ShowcaseSkillRef source_(ShowcaseSkillRefSource_Enum source_) =>
      this(source_: source_);

  @override
  ShowcaseSkillRef bot(String bot) => this(bot: bot);

  @override
  ShowcaseSkillRef note(String note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseSkillRef(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseSkillRef(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseSkillRef call({
    Object? ref = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? bot = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseSkillRef(
      ref: ref == const $CopyWithPlaceholder()
          ? _value.ref
          // ignore: cast_nullable_to_non_nullable
          : ref as String,
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as ShowcaseSkillRefSource_Enum,
      bot: bot == const $CopyWithPlaceholder()
          ? _value.bot
          // ignore: cast_nullable_to_non_nullable
          : bot as String,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String,
    );
  }
}

extension $ShowcaseSkillRefCopyWith on ShowcaseSkillRef {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseSkillRef.copyWith(...)` or like so:`instanceOfShowcaseSkillRef.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseSkillRefCWProxy get copyWith => _$ShowcaseSkillRefCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseSkillRef _$ShowcaseSkillRefFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ShowcaseSkillRef', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['ref', 'source', 'bot', 'note']);
      final val = ShowcaseSkillRef(
        ref: $checkedConvert('ref', (v) => v as String),
        source_: $checkedConvert(
          'source',
          (v) => $enumDecode(_$ShowcaseSkillRefSource_EnumEnumMap, v),
        ),
        bot: $checkedConvert('bot', (v) => v as String),
        note: $checkedConvert('note', (v) => v as String),
      );
      return val;
    }, fieldKeyMap: const {'source_': 'source'});

Map<String, dynamic> _$ShowcaseSkillRefToJson(ShowcaseSkillRef instance) =>
    <String, dynamic>{
      'ref': instance.ref,
      'source': _$ShowcaseSkillRefSource_EnumEnumMap[instance.source_]!,
      'bot': instance.bot,
      'note': instance.note,
    };

const _$ShowcaseSkillRefSource_EnumEnumMap = {
  ShowcaseSkillRefSource_Enum.teach: 'teach',
  ShowcaseSkillRefSource_Enum.plugin: 'plugin',
  ShowcaseSkillRefSource_Enum.example: 'example',
};
