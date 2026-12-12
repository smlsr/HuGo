// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_memory_journal200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListMemoryJournal200ResponseCWProxy {
  ListMemoryJournal200Response items(List<MemoryJournalEntry> items);

  ListMemoryJournal200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMemoryJournal200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMemoryJournal200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMemoryJournal200Response call({
    List<MemoryJournalEntry> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListMemoryJournal200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListMemoryJournal200Response.copyWith.fieldName(...)`
class _$ListMemoryJournal200ResponseCWProxyImpl
    implements _$ListMemoryJournal200ResponseCWProxy {
  const _$ListMemoryJournal200ResponseCWProxyImpl(this._value);

  final ListMemoryJournal200Response _value;

  @override
  ListMemoryJournal200Response items(List<MemoryJournalEntry> items) =>
      this(items: items);

  @override
  ListMemoryJournal200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListMemoryJournal200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListMemoryJournal200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListMemoryJournal200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListMemoryJournal200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<MemoryJournalEntry>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListMemoryJournal200ResponseCopyWith
    on ListMemoryJournal200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListMemoryJournal200Response.copyWith(...)` or like so:`instanceOfListMemoryJournal200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListMemoryJournal200ResponseCWProxy get copyWith =>
      _$ListMemoryJournal200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListMemoryJournal200Response _$ListMemoryJournal200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListMemoryJournal200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListMemoryJournal200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => MemoryJournalEntry.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListMemoryJournal200ResponseToJson(
  ListMemoryJournal200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
