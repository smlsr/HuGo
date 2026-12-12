// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_group_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimGroupCreateRequestCWProxy {
  ScimGroupCreateRequest schemas(List<String>? schemas);

  ScimGroupCreateRequest externalId(String? externalId);

  ScimGroupCreateRequest displayName(String? displayName);

  ScimGroupCreateRequest members(List<ScimGroupMember>? members);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroupCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroupCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroupCreateRequest call({
    List<String>? schemas,
    String? externalId,
    String? displayName,
    List<ScimGroupMember>? members,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimGroupCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimGroupCreateRequest.copyWith.fieldName(...)`
class _$ScimGroupCreateRequestCWProxyImpl
    implements _$ScimGroupCreateRequestCWProxy {
  const _$ScimGroupCreateRequestCWProxyImpl(this._value);

  final ScimGroupCreateRequest _value;

  @override
  ScimGroupCreateRequest schemas(List<String>? schemas) =>
      this(schemas: schemas);

  @override
  ScimGroupCreateRequest externalId(String? externalId) =>
      this(externalId: externalId);

  @override
  ScimGroupCreateRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  ScimGroupCreateRequest members(List<ScimGroupMember>? members) =>
      this(members: members);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroupCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroupCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroupCreateRequest call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? externalId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? members = const $CopyWithPlaceholder(),
  }) {
    return ScimGroupCreateRequest(
      schemas: schemas == const $CopyWithPlaceholder()
          ? _value.schemas
          // ignore: cast_nullable_to_non_nullable
          : schemas as List<String>?,
      externalId: externalId == const $CopyWithPlaceholder()
          ? _value.externalId
          // ignore: cast_nullable_to_non_nullable
          : externalId as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      members: members == const $CopyWithPlaceholder()
          ? _value.members
          // ignore: cast_nullable_to_non_nullable
          : members as List<ScimGroupMember>?,
    );
  }
}

extension $ScimGroupCreateRequestCopyWith on ScimGroupCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfScimGroupCreateRequest.copyWith(...)` or like so:`instanceOfScimGroupCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimGroupCreateRequestCWProxy get copyWith =>
      _$ScimGroupCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimGroupCreateRequest _$ScimGroupCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ScimGroupCreateRequest', json, ($checkedConvert) {
  final val = ScimGroupCreateRequest(
    schemas: $checkedConvert(
      'schemas',
      (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
    ),
    externalId: $checkedConvert('externalId', (v) => v as String?),
    displayName: $checkedConvert('displayName', (v) => v as String?),
    members: $checkedConvert(
      'members',
      (v) => (v as List<dynamic>?)
          ?.map((e) => ScimGroupMember.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$ScimGroupCreateRequestToJson(
  ScimGroupCreateRequest instance,
) => <String, dynamic>{
  'schemas': ?instance.schemas,
  'externalId': ?instance.externalId,
  'displayName': ?instance.displayName,
  'members': ?instance.members?.map((e) => e.toJson()).toList(),
};
