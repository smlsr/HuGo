// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_admin_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformAdminListResponseCWProxy {
  PlatformAdminListResponse items(List<PlatformAdminRecord>? items);

  PlatformAdminListResponse activeCount(int? activeCount);

  PlatformAdminListResponse nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAdminListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAdminListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAdminListResponse call({
    List<PlatformAdminRecord>? items,
    int? activeCount,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformAdminListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformAdminListResponse.copyWith.fieldName(...)`
class _$PlatformAdminListResponseCWProxyImpl
    implements _$PlatformAdminListResponseCWProxy {
  const _$PlatformAdminListResponseCWProxyImpl(this._value);

  final PlatformAdminListResponse _value;

  @override
  PlatformAdminListResponse items(List<PlatformAdminRecord>? items) =>
      this(items: items);

  @override
  PlatformAdminListResponse activeCount(int? activeCount) =>
      this(activeCount: activeCount);

  @override
  PlatformAdminListResponse nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformAdminListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformAdminListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformAdminListResponse call({
    Object? items = const $CopyWithPlaceholder(),
    Object? activeCount = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return PlatformAdminListResponse(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformAdminRecord>?,
      activeCount: activeCount == const $CopyWithPlaceholder()
          ? _value.activeCount
          // ignore: cast_nullable_to_non_nullable
          : activeCount as int?,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $PlatformAdminListResponseCopyWith on PlatformAdminListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformAdminListResponse.copyWith(...)` or like so:`instanceOfPlatformAdminListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformAdminListResponseCWProxy get copyWith =>
      _$PlatformAdminListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformAdminListResponse _$PlatformAdminListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformAdminListResponse',
  json,
  ($checkedConvert) {
    final val = PlatformAdminListResponse(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>?)
            ?.map(
              (e) => PlatformAdminRecord.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      activeCount: $checkedConvert('active_count', (v) => (v as num?)?.toInt()),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'activeCount': 'active_count',
    'nextCursor': 'next_cursor',
  },
);

Map<String, dynamic> _$PlatformAdminListResponseToJson(
  PlatformAdminListResponse instance,
) => <String, dynamic>{
  'items': ?instance.items?.map((e) => e.toJson()).toList(),
  'active_count': ?instance.activeCount,
  'next_cursor': ?instance.nextCursor,
};
