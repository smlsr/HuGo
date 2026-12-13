// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_post_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardPostListCWProxy {
  BoardPostList items(List<BoardPost> items);

  BoardPostList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPostList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPostList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPostList call({List<BoardPost> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardPostList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardPostList.copyWith.fieldName(...)`
class _$BoardPostListCWProxyImpl implements _$BoardPostListCWProxy {
  const _$BoardPostListCWProxyImpl(this._value);

  final BoardPostList _value;

  @override
  BoardPostList items(List<BoardPost> items) => this(items: items);

  @override
  BoardPostList nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardPostList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardPostList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardPostList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return BoardPostList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<BoardPost>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $BoardPostListCopyWith on BoardPostList {
  /// Returns a callable class that can be used as follows: `instanceOfBoardPostList.copyWith(...)` or like so:`instanceOfBoardPostList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardPostListCWProxy get copyWith => _$BoardPostListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardPostList _$BoardPostListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('BoardPostList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = BoardPostList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => BoardPost.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$BoardPostListToJson(BoardPostList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
