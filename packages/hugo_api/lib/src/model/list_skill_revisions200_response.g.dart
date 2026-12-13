// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_skill_revisions200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListSkillRevisions200ResponseCWProxy {
  ListSkillRevisions200Response items(List<SkillRevision> items);

  ListSkillRevisions200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSkillRevisions200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSkillRevisions200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSkillRevisions200Response call({
    List<SkillRevision> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListSkillRevisions200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListSkillRevisions200Response.copyWith.fieldName(...)`
class _$ListSkillRevisions200ResponseCWProxyImpl
    implements _$ListSkillRevisions200ResponseCWProxy {
  const _$ListSkillRevisions200ResponseCWProxyImpl(this._value);

  final ListSkillRevisions200Response _value;

  @override
  ListSkillRevisions200Response items(List<SkillRevision> items) =>
      this(items: items);

  @override
  ListSkillRevisions200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSkillRevisions200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSkillRevisions200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSkillRevisions200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListSkillRevisions200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<SkillRevision>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListSkillRevisions200ResponseCopyWith
    on ListSkillRevisions200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListSkillRevisions200Response.copyWith(...)` or like so:`instanceOfListSkillRevisions200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListSkillRevisions200ResponseCWProxy get copyWith =>
      _$ListSkillRevisions200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListSkillRevisions200Response _$ListSkillRevisions200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListSkillRevisions200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListSkillRevisions200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => SkillRevision.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListSkillRevisions200ResponseToJson(
  ListSkillRevisions200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
