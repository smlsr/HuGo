// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_user.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimUserCWProxy {
  ScimUser schemas(List<String> schemas);

  ScimUser id(String id);

  ScimUser externalId(String? externalId);

  ScimUser userName(String userName);

  ScimUser displayName(String? displayName);

  ScimUser name(ScimName? name);

  ScimUser emails(List<ScimEmail>? emails);

  ScimUser active(bool active);

  ScimUser meta(ScimMeta? meta);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimUser(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimUser(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimUser call({
    List<String> schemas,
    String id,
    String? externalId,
    String userName,
    String? displayName,
    ScimName? name,
    List<ScimEmail>? emails,
    bool active,
    ScimMeta? meta,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimUser.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimUser.copyWith.fieldName(...)`
class _$ScimUserCWProxyImpl implements _$ScimUserCWProxy {
  const _$ScimUserCWProxyImpl(this._value);

  final ScimUser _value;

  @override
  ScimUser schemas(List<String> schemas) => this(schemas: schemas);

  @override
  ScimUser id(String id) => this(id: id);

  @override
  ScimUser externalId(String? externalId) => this(externalId: externalId);

  @override
  ScimUser userName(String userName) => this(userName: userName);

  @override
  ScimUser displayName(String? displayName) => this(displayName: displayName);

  @override
  ScimUser name(ScimName? name) => this(name: name);

  @override
  ScimUser emails(List<ScimEmail>? emails) => this(emails: emails);

  @override
  ScimUser active(bool active) => this(active: active);

  @override
  ScimUser meta(ScimMeta? meta) => this(meta: meta);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimUser(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimUser(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimUser call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? id = const $CopyWithPlaceholder(),
    Object? externalId = const $CopyWithPlaceholder(),
    Object? userName = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? emails = const $CopyWithPlaceholder(),
    Object? active = const $CopyWithPlaceholder(),
    Object? meta = const $CopyWithPlaceholder(),
  }) {
    return ScimUser(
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
      userName: userName == const $CopyWithPlaceholder()
          ? _value.userName
          // ignore: cast_nullable_to_non_nullable
          : userName as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as ScimName?,
      emails: emails == const $CopyWithPlaceholder()
          ? _value.emails
          // ignore: cast_nullable_to_non_nullable
          : emails as List<ScimEmail>?,
      active: active == const $CopyWithPlaceholder()
          ? _value.active
          // ignore: cast_nullable_to_non_nullable
          : active as bool,
      meta: meta == const $CopyWithPlaceholder()
          ? _value.meta
          // ignore: cast_nullable_to_non_nullable
          : meta as ScimMeta?,
    );
  }
}

extension $ScimUserCopyWith on ScimUser {
  /// Returns a callable class that can be used as follows: `instanceOfScimUser.copyWith(...)` or like so:`instanceOfScimUser.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimUserCWProxy get copyWith => _$ScimUserCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimUser _$ScimUserFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ScimUser', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const ['schemas', 'id', 'userName', 'active'],
      );
      final val = ScimUser(
        schemas: $checkedConvert(
          'schemas',
          (v) => (v as List<dynamic>).map((e) => e as String).toList(),
        ),
        id: $checkedConvert('id', (v) => v as String),
        externalId: $checkedConvert('externalId', (v) => v as String?),
        userName: $checkedConvert('userName', (v) => v as String),
        displayName: $checkedConvert('displayName', (v) => v as String?),
        name: $checkedConvert(
          'name',
          (v) =>
              v == null ? null : ScimName.fromJson(v as Map<String, dynamic>),
        ),
        emails: $checkedConvert(
          'emails',
          (v) => (v as List<dynamic>?)
              ?.map((e) => ScimEmail.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        active: $checkedConvert('active', (v) => v as bool),
        meta: $checkedConvert(
          'meta',
          (v) =>
              v == null ? null : ScimMeta.fromJson(v as Map<String, dynamic>),
        ),
      );
      return val;
    });

Map<String, dynamic> _$ScimUserToJson(ScimUser instance) => <String, dynamic>{
  'schemas': instance.schemas,
  'id': instance.id,
  'externalId': ?instance.externalId,
  'userName': instance.userName,
  'displayName': ?instance.displayName,
  'name': ?instance.name?.toJson(),
  'emails': ?instance.emails?.map((e) => e.toJson()).toList(),
  'active': instance.active,
  'meta': ?instance.meta?.toJson(),
};
