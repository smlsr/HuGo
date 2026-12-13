// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_task_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotTaskListCWProxy {
  BotTaskList items(List<BotTask> items);

  BotTaskList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotTaskList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotTaskList(...).copyWith(id: 12, name: "My name")
  /// ````
  BotTaskList call({List<BotTask> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotTaskList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotTaskList.copyWith.fieldName(...)`
class _$BotTaskListCWProxyImpl implements _$BotTaskListCWProxy {
  const _$BotTaskListCWProxyImpl(this._value);

  final BotTaskList _value;

  @override
  BotTaskList items(List<BotTask> items) => this(items: items);

  @override
  BotTaskList nextCursor(String? nextCursor) => this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotTaskList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotTaskList(...).copyWith(id: 12, name: "My name")
  /// ````
  BotTaskList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return BotTaskList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<BotTask>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $BotTaskListCopyWith on BotTaskList {
  /// Returns a callable class that can be used as follows: `instanceOfBotTaskList.copyWith(...)` or like so:`instanceOfBotTaskList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotTaskListCWProxy get copyWith => _$BotTaskListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotTaskList _$BotTaskListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('BotTaskList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = BotTaskList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => BotTask.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$BotTaskListToJson(BotTaskList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
