// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_skills200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListSkills200ResponseCWProxy {
  ListSkills200Response items(List<Skill> items);

  ListSkills200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSkills200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSkills200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSkills200Response call({List<Skill> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListSkills200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListSkills200Response.copyWith.fieldName(...)`
class _$ListSkills200ResponseCWProxyImpl
    implements _$ListSkills200ResponseCWProxy {
  const _$ListSkills200ResponseCWProxyImpl(this._value);

  final ListSkills200Response _value;

  @override
  ListSkills200Response items(List<Skill> items) => this(items: items);

  @override
  ListSkills200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSkills200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSkills200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSkills200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListSkills200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Skill>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListSkills200ResponseCopyWith on ListSkills200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListSkills200Response.copyWith(...)` or like so:`instanceOfListSkills200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListSkills200ResponseCWProxy get copyWith =>
      _$ListSkills200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListSkills200Response _$ListSkills200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListSkills200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListSkills200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Skill.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListSkills200ResponseToJson(
  ListSkills200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
