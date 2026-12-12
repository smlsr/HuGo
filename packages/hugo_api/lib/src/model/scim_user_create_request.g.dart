// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_user_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimUserCreateRequestCWProxy {
  ScimUserCreateRequest schemas(List<String>? schemas);

  ScimUserCreateRequest externalId(String? externalId);

  ScimUserCreateRequest userName(String? userName);

  ScimUserCreateRequest displayName(String? displayName);

  ScimUserCreateRequest name(ScimName? name);

  ScimUserCreateRequest emails(List<ScimEmail>? emails);

  ScimUserCreateRequest active(bool? active);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimUserCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimUserCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimUserCreateRequest call({
    List<String>? schemas,
    String? externalId,
    String? userName,
    String? displayName,
    ScimName? name,
    List<ScimEmail>? emails,
    bool? active,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimUserCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimUserCreateRequest.copyWith.fieldName(...)`
class _$ScimUserCreateRequestCWProxyImpl
    implements _$ScimUserCreateRequestCWProxy {
  const _$ScimUserCreateRequestCWProxyImpl(this._value);

  final ScimUserCreateRequest _value;

  @override
  ScimUserCreateRequest schemas(List<String>? schemas) =>
      this(schemas: schemas);

  @override
  ScimUserCreateRequest externalId(String? externalId) =>
      this(externalId: externalId);

  @override
  ScimUserCreateRequest userName(String? userName) => this(userName: userName);

  @override
  ScimUserCreateRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  ScimUserCreateRequest name(ScimName? name) => this(name: name);

  @override
  ScimUserCreateRequest emails(List<ScimEmail>? emails) => this(emails: emails);

  @override
  ScimUserCreateRequest active(bool? active) => this(active: active);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimUserCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimUserCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimUserCreateRequest call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? externalId = const $CopyWithPlaceholder(),
    Object? userName = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? emails = const $CopyWithPlaceholder(),
    Object? active = const $CopyWithPlaceholder(),
  }) {
    return ScimUserCreateRequest(
      schemas: schemas == const $CopyWithPlaceholder()
          ? _value.schemas
          // ignore: cast_nullable_to_non_nullable
          : schemas as List<String>?,
      externalId: externalId == const $CopyWithPlaceholder()
          ? _value.externalId
          // ignore: cast_nullable_to_non_nullable
          : externalId as String?,
      userName: userName == const $CopyWithPlaceholder()
          ? _value.userName
          // ignore: cast_nullable_to_non_nullable
          : userName as String?,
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
          : active as bool?,
    );
  }
}

extension $ScimUserCreateRequestCopyWith on ScimUserCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfScimUserCreateRequest.copyWith(...)` or like so:`instanceOfScimUserCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimUserCreateRequestCWProxy get copyWith =>
      _$ScimUserCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimUserCreateRequest _$ScimUserCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ScimUserCreateRequest', json, ($checkedConvert) {
  final val = ScimUserCreateRequest(
    schemas: $checkedConvert(
      'schemas',
      (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
    ),
    externalId: $checkedConvert('externalId', (v) => v as String?),
    userName: $checkedConvert('userName', (v) => v as String?),
    displayName: $checkedConvert('displayName', (v) => v as String?),
    name: $checkedConvert(
      'name',
      (v) => v == null ? null : ScimName.fromJson(v as Map<String, dynamic>),
    ),
    emails: $checkedConvert(
      'emails',
      (v) => (v as List<dynamic>?)
          ?.map((e) => ScimEmail.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    active: $checkedConvert('active', (v) => v as bool?),
  );
  return val;
});

Map<String, dynamic> _$ScimUserCreateRequestToJson(
  ScimUserCreateRequest instance,
) => <String, dynamic>{
  'schemas': ?instance.schemas,
  'externalId': ?instance.externalId,
  'userName': ?instance.userName,
  'displayName': ?instance.displayName,
  'name': ?instance.name?.toJson(),
  'emails': ?instance.emails?.map((e) => e.toJson()).toList(),
  'active': ?instance.active,
};
