// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'model_profile_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ModelProfileListCWProxy {
  ModelProfileList items(List<ModelProfile> items);

  ModelProfileList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ModelProfileList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ModelProfileList(...).copyWith(id: 12, name: "My name")
  /// ````
  ModelProfileList call({List<ModelProfile> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfModelProfileList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfModelProfileList.copyWith.fieldName(...)`
class _$ModelProfileListCWProxyImpl implements _$ModelProfileListCWProxy {
  const _$ModelProfileListCWProxyImpl(this._value);

  final ModelProfileList _value;

  @override
  ModelProfileList items(List<ModelProfile> items) => this(items: items);

  @override
  ModelProfileList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ModelProfileList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ModelProfileList(...).copyWith(id: 12, name: "My name")
  /// ````
  ModelProfileList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ModelProfileList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ModelProfile>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ModelProfileListCopyWith on ModelProfileList {
  /// Returns a callable class that can be used as follows: `instanceOfModelProfileList.copyWith(...)` or like so:`instanceOfModelProfileList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ModelProfileListCWProxy get copyWith => _$ModelProfileListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ModelProfileList _$ModelProfileListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ModelProfileList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = ModelProfileList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => ModelProfile.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ModelProfileListToJson(ModelProfileList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
