// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'knowledge_revision_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KnowledgeRevisionListCWProxy {
  KnowledgeRevisionList items(List<KnowledgeRevision> items);

  KnowledgeRevisionList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeRevisionList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeRevisionList(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeRevisionList call({
    List<KnowledgeRevision> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKnowledgeRevisionList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKnowledgeRevisionList.copyWith.fieldName(...)`
class _$KnowledgeRevisionListCWProxyImpl
    implements _$KnowledgeRevisionListCWProxy {
  const _$KnowledgeRevisionListCWProxyImpl(this._value);

  final KnowledgeRevisionList _value;

  @override
  KnowledgeRevisionList items(List<KnowledgeRevision> items) =>
      this(items: items);

  @override
  KnowledgeRevisionList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KnowledgeRevisionList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KnowledgeRevisionList(...).copyWith(id: 12, name: "My name")
  /// ````
  KnowledgeRevisionList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return KnowledgeRevisionList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<KnowledgeRevision>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $KnowledgeRevisionListCopyWith on KnowledgeRevisionList {
  /// Returns a callable class that can be used as follows: `instanceOfKnowledgeRevisionList.copyWith(...)` or like so:`instanceOfKnowledgeRevisionList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KnowledgeRevisionListCWProxy get copyWith =>
      _$KnowledgeRevisionListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KnowledgeRevisionList _$KnowledgeRevisionListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('KnowledgeRevisionList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = KnowledgeRevisionList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => KnowledgeRevision.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$KnowledgeRevisionListToJson(
  KnowledgeRevisionList instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
