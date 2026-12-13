// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'scim_group_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ScimGroupListResponseCWProxy {
  ScimGroupListResponse schemas(List<String> schemas);

  ScimGroupListResponse totalResults(int totalResults);

  ScimGroupListResponse startIndex(int startIndex);

  ScimGroupListResponse itemsPerPage(int itemsPerPage);

  ScimGroupListResponse resources(List<ScimGroup> resources);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroupListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroupListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroupListResponse call({
    List<String> schemas,
    int totalResults,
    int startIndex,
    int itemsPerPage,
    List<ScimGroup> resources,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfScimGroupListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfScimGroupListResponse.copyWith.fieldName(...)`
class _$ScimGroupListResponseCWProxyImpl
    implements _$ScimGroupListResponseCWProxy {
  const _$ScimGroupListResponseCWProxyImpl(this._value);

  final ScimGroupListResponse _value;

  @override
  ScimGroupListResponse schemas(List<String> schemas) => this(schemas: schemas);

  @override
  ScimGroupListResponse totalResults(int totalResults) =>
      this(totalResults: totalResults);

  @override
  ScimGroupListResponse startIndex(int startIndex) =>
      this(startIndex: startIndex);

  @override
  ScimGroupListResponse itemsPerPage(int itemsPerPage) =>
      this(itemsPerPage: itemsPerPage);

  @override
  ScimGroupListResponse resources(List<ScimGroup> resources) =>
      this(resources: resources);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ScimGroupListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ScimGroupListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ScimGroupListResponse call({
    Object? schemas = const $CopyWithPlaceholder(),
    Object? totalResults = const $CopyWithPlaceholder(),
    Object? startIndex = const $CopyWithPlaceholder(),
    Object? itemsPerPage = const $CopyWithPlaceholder(),
    Object? resources = const $CopyWithPlaceholder(),
  }) {
    return ScimGroupListResponse(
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
          : resources as List<ScimGroup>,
    );
  }
}

extension $ScimGroupListResponseCopyWith on ScimGroupListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfScimGroupListResponse.copyWith(...)` or like so:`instanceOfScimGroupListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ScimGroupListResponseCWProxy get copyWith =>
      _$ScimGroupListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ScimGroupListResponse _$ScimGroupListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ScimGroupListResponse', json, ($checkedConvert) {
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
  final val = ScimGroupListResponse(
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
          .map((e) => ScimGroup.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
}, fieldKeyMap: const {'resources': 'Resources'});

Map<String, dynamic> _$ScimGroupListResponseToJson(
  ScimGroupListResponse instance,
) => <String, dynamic>{
  'schemas': instance.schemas,
  'totalResults': instance.totalResults,
  'startIndex': instance.startIndex,
  'itemsPerPage': instance.itemsPerPage,
  'Resources': instance.resources.map((e) => e.toJson()).toList(),
};
