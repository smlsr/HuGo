// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_meta.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimMetaCWProxy {
  ScimMeta resourceType(String resourceType);

  ScimMeta created(DateTime? created);

  ScimMeta lastModified(DateTime? lastModified);

  ScimMeta location(String? location);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimMeta(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimMeta(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimMeta call({
    String resourceType,
    DateTime? created,
    DateTime? lastModified,
    String? location,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimMeta.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimMeta.copyWith.fieldName(...)`
class _$ScimMetaCWProxyImpl implements _$ScimMetaCWProxy {
  const _$ScimMetaCWProxyImpl(this._value);

  final ScimMeta _value;

  @override
  ScimMeta resourceType(String resourceType) =>
      this(resourceType: resourceType);

  @override
  ScimMeta created(DateTime? created) => this(created: created);

  @override
  ScimMeta lastModified(DateTime? lastModified) =>
      this(lastModified: lastModified);

  @override
  ScimMeta location(String? location) => this(location: location);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimMeta(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimMeta(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimMeta call({
    Object? resourceType = const $CopyWithPlaceholder(),
    Object? created = const $CopyWithPlaceholder(),
    Object? lastModified = const $CopyWithPlaceholder(),
    Object? location = const $CopyWithPlaceholder(),
  }) {
    return ScimMeta(
      resourceType: resourceType == const $CopyWithPlaceholder()
          ? _value.resourceType
          // ignore: cast_nullable_to_non_nullable
          : resourceType as String,
      created: created == const $CopyWithPlaceholder()
          ? _value.created
          // ignore: cast_nullable_to_non_nullable
          : created as DateTime?,
      lastModified: lastModified == const $CopyWithPlaceholder()
          ? _value.lastModified
          // ignore: cast_nullable_to_non_nullable
          : lastModified as DateTime?,
      location: location == const $CopyWithPlaceholder()
          ? _value.location
          // ignore: cast_nullable_to_non_nullable
          : location as String?,
    );
  }
}

extension $ScimMetaCopyWith on ScimMeta {
  /// Returns a callable class that can be used as follows: `instanceOfScimMeta.copyWith(...)` or like so:`instanceOfScimMeta.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimMetaCWProxy get copyWith => _$ScimMetaCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimMeta _$ScimMetaFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimMeta', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['resourceType']);
      final val = ScimMeta(
        resourceType: $checkedConvert('resourceType', (v) => v as String),
        created: $checkedConvert(
          'created',
          (v) => v == null ? null : DateTime.parse(v as String),
        ),
        lastModified: $checkedConvert(
          'lastModified',
          (v) => v == null ? null : DateTime.parse(v as String),
        ),
        location: $checkedConvert('location', (v) => v as String?),
      );
      return val;
    });

Map<String, dynamic> _$ScimMetaToJson(ScimMeta instance) => <String, dynamic>{
  'resourceType': instance.resourceType,
  'created': ?instance.created?.toIso8601String(),
  'lastModified': ?instance.lastModified?.toIso8601String(),
  'location': ?instance.location,
};
