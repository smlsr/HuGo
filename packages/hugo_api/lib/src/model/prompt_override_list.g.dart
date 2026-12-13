// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_override_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptOverrideListCWProxy {
  PromptOverrideList items(List<PromptOverride> items);

  PromptOverrideList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideList(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideList call({List<PromptOverride> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptOverrideList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptOverrideList.copyWith.fieldName(...)`
class _$PromptOverrideListCWProxyImpl implements _$PromptOverrideListCWProxy {
  const _$PromptOverrideListCWProxyImpl(this._value);

  final PromptOverrideList _value;

  @override
  PromptOverrideList items(List<PromptOverride> items) => this(items: items);

  @override
  PromptOverrideList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideList(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return PromptOverrideList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PromptOverride>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $PromptOverrideListCopyWith on PromptOverrideList {
  /// Returns a callable class that can be used as follows: `instanceOfPromptOverrideList.copyWith(...)` or like so:`instanceOfPromptOverrideList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptOverrideListCWProxy get copyWith =>
      _$PromptOverrideListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptOverrideList _$PromptOverrideListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PromptOverrideList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = PromptOverrideList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => PromptOverride.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$PromptOverrideListToJson(PromptOverrideList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
