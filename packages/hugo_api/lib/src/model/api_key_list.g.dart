// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'api_key_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ApiKeyListCWProxy {
  ApiKeyList items(List<ApiKey> items);

  ApiKeyList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApiKeyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApiKeyList(...).copyWith(id: 12, name: "My name")
  /// ````
  ApiKeyList call({List<ApiKey> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfApiKeyList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfApiKeyList.copyWith.fieldName(...)`
class _$ApiKeyListCWProxyImpl implements _$ApiKeyListCWProxy {
  const _$ApiKeyListCWProxyImpl(this._value);

  final ApiKeyList _value;

  @override
  ApiKeyList items(List<ApiKey> items) => this(items: items);

  @override
  ApiKeyList nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ApiKeyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ApiKeyList(...).copyWith(id: 12, name: "My name")
  /// ````
  ApiKeyList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ApiKeyList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ApiKey>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ApiKeyListCopyWith on ApiKeyList {
  /// Returns a callable class that can be used as follows: `instanceOfApiKeyList.copyWith(...)` or like so:`instanceOfApiKeyList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ApiKeyListCWProxy get copyWith => _$ApiKeyListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ApiKeyList _$ApiKeyListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ApiKeyList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = ApiKeyList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => ApiKey.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ApiKeyListToJson(ApiKeyList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
