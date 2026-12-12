// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_skill_files200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListSkillFiles200ResponseCWProxy {
  ListSkillFiles200Response items(List<SkillFile> items);

  ListSkillFiles200Response revision(int? revision);

  ListSkillFiles200Response bundleDigest(String? bundleDigest);

  ListSkillFiles200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSkillFiles200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSkillFiles200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSkillFiles200Response call({
    List<SkillFile> items,
    int? revision,
    String? bundleDigest,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListSkillFiles200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListSkillFiles200Response.copyWith.fieldName(...)`
class _$ListSkillFiles200ResponseCWProxyImpl
    implements _$ListSkillFiles200ResponseCWProxy {
  const _$ListSkillFiles200ResponseCWProxyImpl(this._value);

  final ListSkillFiles200Response _value;

  @override
  ListSkillFiles200Response items(List<SkillFile> items) => this(items: items);

  @override
  ListSkillFiles200Response revision(int? revision) => this(revision: revision);

  @override
  ListSkillFiles200Response bundleDigest(String? bundleDigest) =>
      this(bundleDigest: bundleDigest);

  @override
  ListSkillFiles200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSkillFiles200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSkillFiles200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSkillFiles200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? bundleDigest = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListSkillFiles200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<SkillFile>,
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as int?,
      bundleDigest: bundleDigest == const $CopyWithPlaceholder()
          ? _value.bundleDigest
          // ignore: cast_nullable_to_non_nullable
          : bundleDigest as String?,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListSkillFiles200ResponseCopyWith on ListSkillFiles200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListSkillFiles200Response.copyWith(...)` or like so:`instanceOfListSkillFiles200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListSkillFiles200ResponseCWProxy get copyWith =>
      _$ListSkillFiles200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListSkillFiles200Response _$ListSkillFiles200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListSkillFiles200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListSkillFiles200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => SkillFile.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
      bundleDigest: $checkedConvert('bundle_digest', (v) => v as String?),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'bundleDigest': 'bundle_digest',
    'nextCursor': 'next_cursor',
  },
);

Map<String, dynamic> _$ListSkillFiles200ResponseToJson(
  ListSkillFiles200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'revision': ?instance.revision,
  'bundle_digest': ?instance.bundleDigest,
  'next_cursor': ?instance.nextCursor,
};
