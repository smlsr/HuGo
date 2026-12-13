// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'user_token_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UserTokenListCWProxy {
  UserTokenList items(List<UserTokenSummary> items);

  UserTokenList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserTokenList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserTokenList(...).copyWith(id: 12, name: "My name")
  /// ````
  UserTokenList call({List<UserTokenSummary> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUserTokenList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUserTokenList.copyWith.fieldName(...)`
class _$UserTokenListCWProxyImpl implements _$UserTokenListCWProxy {
  const _$UserTokenListCWProxyImpl(this._value);

  final UserTokenList _value;

  @override
  UserTokenList items(List<UserTokenSummary> items) => this(items: items);

  @override
  UserTokenList nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UserTokenList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UserTokenList(...).copyWith(id: 12, name: "My name")
  /// ````
  UserTokenList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return UserTokenList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<UserTokenSummary>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $UserTokenListCopyWith on UserTokenList {
  /// Returns a callable class that can be used as follows: `instanceOfUserTokenList.copyWith(...)` or like so:`instanceOfUserTokenList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UserTokenListCWProxy get copyWith => _$UserTokenListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UserTokenList _$UserTokenListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('UserTokenList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = UserTokenList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => UserTokenSummary.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$UserTokenListToJson(UserTokenList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
