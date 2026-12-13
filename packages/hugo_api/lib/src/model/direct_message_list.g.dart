// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'direct_message_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DirectMessageListCWProxy {
  DirectMessageList items(List<DirectMessage> items);

  DirectMessageList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageList(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageList call({List<DirectMessage> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDirectMessageList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDirectMessageList.copyWith.fieldName(...)`
class _$DirectMessageListCWProxyImpl implements _$DirectMessageListCWProxy {
  const _$DirectMessageListCWProxyImpl(this._value);

  final DirectMessageList _value;

  @override
  DirectMessageList items(List<DirectMessage> items) => this(items: items);

  @override
  DirectMessageList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DirectMessageList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DirectMessageList(...).copyWith(id: 12, name: "My name")
  /// ````
  DirectMessageList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return DirectMessageList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<DirectMessage>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $DirectMessageListCopyWith on DirectMessageList {
  /// Returns a callable class that can be used as follows: `instanceOfDirectMessageList.copyWith(...)` or like so:`instanceOfDirectMessageList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DirectMessageListCWProxy get copyWith =>
      _$DirectMessageListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DirectMessageList _$DirectMessageListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('DirectMessageList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = DirectMessageList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => DirectMessage.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$DirectMessageListToJson(DirectMessageList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
