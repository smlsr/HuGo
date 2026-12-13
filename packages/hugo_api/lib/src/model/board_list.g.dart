// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardListCWProxy {
  BoardList items(List<Board> items);

  BoardList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardList call({List<Board> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardList.copyWith.fieldName(...)`
class _$BoardListCWProxyImpl implements _$BoardListCWProxy {
  const _$BoardListCWProxyImpl(this._value);

  final BoardList _value;

  @override
  BoardList items(List<Board> items) => this(items: items);

  @override
  BoardList nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return BoardList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Board>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $BoardListCopyWith on BoardList {
  /// Returns a callable class that can be used as follows: `instanceOfBoardList.copyWith(...)` or like so:`instanceOfBoardList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardListCWProxy get copyWith => _$BoardListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardList _$BoardListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('BoardList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = BoardList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => Board.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$BoardListToJson(BoardList instance) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
