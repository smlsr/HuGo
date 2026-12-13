// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_topic_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardTopicListCWProxy {
  BoardTopicList items(List<BoardTopic> items);

  BoardTopicList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicList call({List<BoardTopic> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardTopicList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardTopicList.copyWith.fieldName(...)`
class _$BoardTopicListCWProxyImpl implements _$BoardTopicListCWProxy {
  const _$BoardTopicListCWProxyImpl(this._value);

  final BoardTopicList _value;

  @override
  BoardTopicList items(List<BoardTopic> items) => this(items: items);

  @override
  BoardTopicList nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardTopicList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardTopicList(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardTopicList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return BoardTopicList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<BoardTopic>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $BoardTopicListCopyWith on BoardTopicList {
  /// Returns a callable class that can be used as follows: `instanceOfBoardTopicList.copyWith(...)` or like so:`instanceOfBoardTopicList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardTopicListCWProxy get copyWith => _$BoardTopicListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardTopicList _$BoardTopicListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('BoardTopicList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = BoardTopicList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => BoardTopic.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$BoardTopicListToJson(BoardTopicList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
