// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_plan_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformPlanListResponseCWProxy {
  PlatformPlanListResponse items(List<PlatformPlan> items);

  PlatformPlanListResponse nextCursor(String? nextCursor);

  PlatformPlanListResponse totalCount(int? totalCount);

  PlatformPlanListResponse activeCount(int? activeCount);

  PlatformPlanListResponse archivedCount(int? archivedCount);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformPlanListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformPlanListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformPlanListResponse call({
    List<PlatformPlan> items,
    String? nextCursor,
    int? totalCount,
    int? activeCount,
    int? archivedCount,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformPlanListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformPlanListResponse.copyWith.fieldName(...)`
class _$PlatformPlanListResponseCWProxyImpl
    implements _$PlatformPlanListResponseCWProxy {
  const _$PlatformPlanListResponseCWProxyImpl(this._value);

  final PlatformPlanListResponse _value;

  @override
  PlatformPlanListResponse items(List<PlatformPlan> items) =>
      this(items: items);

  @override
  PlatformPlanListResponse nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  PlatformPlanListResponse totalCount(int? totalCount) =>
      this(totalCount: totalCount);

  @override
  PlatformPlanListResponse activeCount(int? activeCount) =>
      this(activeCount: activeCount);

  @override
  PlatformPlanListResponse archivedCount(int? archivedCount) =>
      this(archivedCount: archivedCount);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformPlanListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformPlanListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformPlanListResponse call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
    Object? totalCount = const $CopyWithPlaceholder(),
    Object? activeCount = const $CopyWithPlaceholder(),
    Object? archivedCount = const $CopyWithPlaceholder(),
  }) {
    return PlatformPlanListResponse(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformPlan>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
      totalCount: totalCount == const $CopyWithPlaceholder()
          ? _value.totalCount
          // ignore: cast_nullable_to_non_nullable
          : totalCount as int?,
      activeCount: activeCount == const $CopyWithPlaceholder()
          ? _value.activeCount
          // ignore: cast_nullable_to_non_nullable
          : activeCount as int?,
      archivedCount: archivedCount == const $CopyWithPlaceholder()
          ? _value.archivedCount
          // ignore: cast_nullable_to_non_nullable
          : archivedCount as int?,
    );
  }
}

extension $PlatformPlanListResponseCopyWith on PlatformPlanListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformPlanListResponse.copyWith(...)` or like so:`instanceOfPlatformPlanListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformPlanListResponseCWProxy get copyWith =>
      _$PlatformPlanListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformPlanListResponse _$PlatformPlanListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformPlanListResponse',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = PlatformPlanListResponse(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => PlatformPlan.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      totalCount: $checkedConvert('total_count', (v) => (v as num?)?.toInt()),
      activeCount: $checkedConvert('active_count', (v) => (v as num?)?.toInt()),
      archivedCount: $checkedConvert(
        'archived_count',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'nextCursor': 'next_cursor',
    'totalCount': 'total_count',
    'activeCount': 'active_count',
    'archivedCount': 'archived_count',
  },
);

Map<String, dynamic> _$PlatformPlanListResponseToJson(
  PlatformPlanListResponse instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
  'total_count': ?instance.totalCount,
  'active_count': ?instance.activeCount,
  'archived_count': ?instance.archivedCount,
};
