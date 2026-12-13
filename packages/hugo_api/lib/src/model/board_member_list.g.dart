// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_member_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardMemberListCWProxy {
  BoardMemberList items(List<BoardMember> items);

  BoardMemberList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardMemberList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardMemberList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardMemberList call({List<BoardMember> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardMemberList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardMemberList.copyWith.fieldName(...)`
class _$BoardMemberListCWProxyImpl implements _$BoardMemberListCWProxy {
  const _$BoardMemberListCWProxyImpl(this._value);

  final BoardMemberList _value;

  @override
  BoardMemberList items(List<BoardMember> items) => this(items: items);

  @override
  BoardMemberList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardMemberList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardMemberList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardMemberList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return BoardMemberList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<BoardMember>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $BoardMemberListCopyWith on BoardMemberList {
  /// Returns a callable class that can be used as follows: `instanceOfBoardMemberList.copyWith(...)` or like so:`instanceOfBoardMemberList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardMemberListCWProxy get copyWith => _$BoardMemberListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardMemberList _$BoardMemberListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('BoardMemberList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = BoardMemberList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => BoardMember.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$BoardMemberListToJson(BoardMemberList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
