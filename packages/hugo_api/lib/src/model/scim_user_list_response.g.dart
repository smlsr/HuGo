// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_user_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimUserListResponseCWProxy {
  ScimUserListResponse schemas(List<String> schemas);

  ScimUserListResponse totalResults(int totalResults);

  ScimUserListResponse startIndex(int startIndex);

  ScimUserListResponse itemsPerPage(int itemsPerPage);

  ScimUserListResponse resources(List<ScimUser> resources);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimUserListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimUserListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimUserListResponse call({
    List<String> schemas,
    int totalResults,
    int startIndex,
    int itemsPerPage,
    List<ScimUser> resources,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimUserListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimUserListResponse.copyWith.fieldName(...)`
class _$ScimUserListResponseCWProxyImpl
    implements _$ScimUserListResponseCWProxy {
  const _$ScimUserListResponseCWProxyImpl(this._value);

  final ScimUserListResponse _value;

  @override
  ScimUserListResponse schemas(List<String> schemas) => this(schemas: schemas);

  @override
  ScimUserListResponse totalResults(int totalResults) =>
      this(totalResults: totalResults);

  @override
  ScimUserListResponse startIndex(int startIndex) =>
      this(startIndex: startIndex);

  @override
  ScimUserListResponse itemsPerPage(int itemsPerPage) =>
      this(itemsPerPage: itemsPerPage);

  @override
  ScimUserListResponse resources(List<ScimUser> resources) =>
      this(resources: resources);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimUserListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimUserListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimUserListResponse call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? totalResults = const $CopyWithPlaceholder(),
    Object? startIndex = const $CopyWithPlaceholder(),
    Object? itemsPerPage = const $CopyWithPlaceholder(),
    Object? resources = const $CopyWithPlaceholder(),
  }) {
    return ScimUserListResponse(
      schemas: schemas == const $CopyWithPlaceholder()
          ? _value.schemas
          // ignore: cast_nullable_to_non_nullable
          : schemas as List<String>,
      totalResults: totalResults == const $CopyWithPlaceholder()
          ? _value.totalResults
          // ignore: cast_nullable_to_non_nullable
          : totalResults as int,
      startIndex: startIndex == const $CopyWithPlaceholder()
          ? _value.startIndex
          // ignore: cast_nullable_to_non_nullable
          : startIndex as int,
      itemsPerPage: itemsPerPage == const $CopyWithPlaceholder()
          ? _value.itemsPerPage
          // ignore: cast_nullable_to_non_nullable
          : itemsPerPage as int,
      resources: resources == const $CopyWithPlaceholder()
          ? _value.resources
          // ignore: cast_nullable_to_non_nullable
          : resources as List<ScimUser>,
    );
  }
}

extension $ScimUserListResponseCopyWith on ScimUserListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfScimUserListResponse.copyWith(...)` or like so:`instanceOfScimUserListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimUserListResponseCWProxy get copyWith =>
      _$ScimUserListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimUserListResponse _$ScimUserListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ScimUserListResponse', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const [
      'schemas',
      'totalResults',
      'startIndex',
      'itemsPerPage',
      'Resources',
    ],
  );
  final val = ScimUserListResponse(
    schemas: $checkedConvert(
      'schemas',
      (v) => (v as List<dynamic>).map((e) => e as String).toList(),
    ),
    totalResults: $checkedConvert('totalResults', (v) => (v as num).toInt()),
    startIndex: $checkedConvert('startIndex', (v) => (v as num).toInt()),
    itemsPerPage: $checkedConvert('itemsPerPage', (v) => (v as num).toInt()),
    resources: $checkedConvert(
      'Resources',
      (v) => (v as List<dynamic>)
          .map((e) => ScimUser.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
}, fieldKeyMap: const {'resources': 'Resources'});

Map<String, dynamic> _$ScimUserListResponseToJson(
  ScimUserListResponse instance,
) => <String, dynamic>{
  'schemas': instance.schemas,
  'totalResults': instance.totalResults,
  'startIndex': instance.startIndex,
  'itemsPerPage': instance.itemsPerPage,
  'Resources': instance.resources.map((e) => e.toJson()).toList(),
};
