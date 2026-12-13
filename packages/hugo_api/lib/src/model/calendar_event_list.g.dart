// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'calendar_event_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CalendarEventListCWProxy {
  CalendarEventList items(List<CalendarEvent> items);

  CalendarEventList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarEventList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarEventList(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarEventList call({List<CalendarEvent> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCalendarEventList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCalendarEventList.copyWith.fieldName(...)`
class _$CalendarEventListCWProxyImpl implements _$CalendarEventListCWProxy {
  const _$CalendarEventListCWProxyImpl(this._value);

  final CalendarEventList _value;

  @override
  CalendarEventList items(List<CalendarEvent> items) => this(items: items);

  @override
  CalendarEventList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CalendarEventList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CalendarEventList(...).copyWith(id: 12, name: "My name")
  /// ````
  CalendarEventList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return CalendarEventList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<CalendarEvent>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $CalendarEventListCopyWith on CalendarEventList {
  /// Returns a callable class that can be used as follows: `instanceOfCalendarEventList.copyWith(...)` or like so:`instanceOfCalendarEventList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CalendarEventListCWProxy get copyWith =>
      _$CalendarEventListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CalendarEventList _$CalendarEventListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('CalendarEventList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = CalendarEventList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => CalendarEvent.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$CalendarEventListToJson(CalendarEventList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
