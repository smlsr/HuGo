// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_override_revision_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptOverrideRevisionListCWProxy {
  PromptOverrideRevisionList items(List<PromptOverrideRevision> items);

  PromptOverrideRevisionList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideRevisionList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideRevisionList(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideRevisionList call({
    List<PromptOverrideRevision> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptOverrideRevisionList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptOverrideRevisionList.copyWith.fieldName(...)`
class _$PromptOverrideRevisionListCWProxyImpl
    implements _$PromptOverrideRevisionListCWProxy {
  const _$PromptOverrideRevisionListCWProxyImpl(this._value);

  final PromptOverrideRevisionList _value;

  @override
  PromptOverrideRevisionList items(List<PromptOverrideRevision> items) =>
      this(items: items);

  @override
  PromptOverrideRevisionList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideRevisionList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideRevisionList(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideRevisionList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return PromptOverrideRevisionList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PromptOverrideRevision>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $PromptOverrideRevisionListCopyWith on PromptOverrideRevisionList {
  /// Returns a callable class that can be used as follows: `instanceOfPromptOverrideRevisionList.copyWith(...)` or like so:`instanceOfPromptOverrideRevisionList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptOverrideRevisionListCWProxy get copyWith =>
      _$PromptOverrideRevisionListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptOverrideRevisionList _$PromptOverrideRevisionListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PromptOverrideRevisionList',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = PromptOverrideRevisionList(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map(
              (e) => PromptOverrideRevision.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$PromptOverrideRevisionListToJson(
  PromptOverrideRevisionList instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
