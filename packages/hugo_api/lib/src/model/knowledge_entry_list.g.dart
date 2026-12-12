// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'knowledge_entry_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KnowledgeEntryListCWProxy {
  KnowledgeEntryList items(List<KnowledgeEntry> items);

  KnowledgeEntryList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeEntryList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeEntryList(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeEntryList call({List<KnowledgeEntry> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKnowledgeEntryList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKnowledgeEntryList.copyWith.fieldName(...)`
class _$KnowledgeEntryListCWProxyImpl implements _$KnowledgeEntryListCWProxy {
  const _$KnowledgeEntryListCWProxyImpl(this._value);

  final KnowledgeEntryList _value;

  @override
  KnowledgeEntryList items(List<KnowledgeEntry> items) => this(items: items);

  @override
  KnowledgeEntryList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeEntryList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeEntryList(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeEntryList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return KnowledgeEntryList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<KnowledgeEntry>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $KnowledgeEntryListCopyWith on KnowledgeEntryList {
  /// Returns a callable class that can be used as follows: `instanceOfKnowledgeEntryList.copyWith(...)` or like so:`instanceOfKnowledgeEntryList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KnowledgeEntryListCWProxy get copyWith =>
      _$KnowledgeEntryListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KnowledgeEntryList _$KnowledgeEntryListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('KnowledgeEntryList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = KnowledgeEntryList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => KnowledgeEntry.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$KnowledgeEntryListToJson(KnowledgeEntryList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
