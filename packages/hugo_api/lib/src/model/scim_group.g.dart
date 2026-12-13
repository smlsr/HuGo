// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_group.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimGroupCWProxy {
  ScimGroup schemas(List<String> schemas);

  ScimGroup id(String id);

  ScimGroup externalId(String? externalId);

  ScimGroup displayName(String displayName);

  ScimGroup members(List<ScimGroupMember>? members);

  ScimGroup meta(ScimMeta? meta);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroup(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroup(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroup call({
    List<String> schemas,
    String id,
    String? externalId,
    String displayName,
    List<ScimGroupMember>? members,
    ScimMeta? meta,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimGroup.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimGroup.copyWith.fieldName(...)`
class _$ScimGroupCWProxyImpl implements _$ScimGroupCWProxy {
  const _$ScimGroupCWProxyImpl(this._value);

  final ScimGroup _value;

  @override
  ScimGroup schemas(List<String> schemas) => this(schemas: schemas);

  @override
  ScimGroup id(String id) => this(id: id);

  @override
  ScimGroup externalId(String? externalId) => this(externalId: externalId);

  @override
  ScimGroup displayName(String displayName) => this(displayName: displayName);

  @override
  ScimGroup members(List<ScimGroupMember>? members) => this(members: members);

  @override
  ScimGroup meta(ScimMeta? meta) => this(meta: meta);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroup(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroup(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroup call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? id = const $CopyWithPlaceholder(),
    Object? externalId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? members = const $CopyWithPlaceholder(),
    Object? meta = const $CopyWithPlaceholder(),
  }) {
    return ScimGroup(
      schemas: schemas == const $CopyWithPlaceholder()
          ? _value.schemas
          // ignore: cast_nullable_to_non_nullable
          : schemas as List<String>,
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      externalId: externalId == const $CopyWithPlaceholder()
          ? _value.externalId
          // ignore: cast_nullable_to_non_nullable
          : externalId as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      members: members == const $CopyWithPlaceholder()
          ? _value.members
          // ignore: cast_nullable_to_non_nullable
          : members as List<ScimGroupMember>?,
      meta: meta == const $CopyWithPlaceholder()
          ? _value.meta
          // ignore: cast_nullable_to_non_nullable
          : meta as ScimMeta?,
    );
  }
}

extension $ScimGroupCopyWith on ScimGroup {
  /// Returns a callable class that can be used as follows: `instanceOfScimGroup.copyWith(...)` or like so:`instanceOfScimGroup.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimGroupCWProxy get copyWith => _$ScimGroupCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimGroup _$ScimGroupFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimGroup', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['schemas', 'id', 'displayName']);
      final val = ScimGroup(
        schemas: $checkedConvert(
          'schemas',
          (v) => (v as List<dynamic>).map((e) => e as String).toList(),
        ),
        id: $checkedConvert('id', (v) => v as String),
        externalId: $checkedConvert('externalId', (v) => v as String?),
        displayName: $checkedConvert('displayName', (v) => v as String),
        members: $checkedConvert(
          'members',
          (v) => (v as List<dynamic>?)
              ?.map((e) => ScimGroupMember.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        meta: $checkedConvert(
          'meta',
          (v) =>
              v == null ? null : ScimMeta.fromJson(v as Map<String, dynamic>),
        ),
      );
      return val;
    });

Map<String, dynamic> _$ScimGroupToJson(ScimGroup instance) => <String, dynamic>{
  'schemas': instance.schemas,
  'id': instance.id,
  'externalId': ?instance.externalId,
  'displayName': instance.displayName,
  'members': ?instance.members?.map((e) => e.toJson()).toList(),
  'meta': ?instance.meta?.toJson(),
};
