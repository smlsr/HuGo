// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_secret_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformSecretListResponseCWProxy {
  PlatformSecretListResponse items(List<PlatformSecretMetadata>? items);

  PlatformSecretListResponse externalStatuses(
    List<PlatformSecretExternalStatus>? externalStatuses,
  );

  PlatformSecretListResponse nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformSecretListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformSecretListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformSecretListResponse call({
    List<PlatformSecretMetadata>? items,
    List<PlatformSecretExternalStatus>? externalStatuses,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformSecretListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformSecretListResponse.copyWith.fieldName(...)`
class _$PlatformSecretListResponseCWProxyImpl
    implements _$PlatformSecretListResponseCWProxy {
  const _$PlatformSecretListResponseCWProxyImpl(this._value);

  final PlatformSecretListResponse _value;

  @override
  PlatformSecretListResponse items(List<PlatformSecretMetadata>? items) =>
      this(items: items);

  @override
  PlatformSecretListResponse externalStatuses(
    List<PlatformSecretExternalStatus>? externalStatuses,
  ) => this(externalStatuses: externalStatuses);

  @override
  PlatformSecretListResponse nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformSecretListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformSecretListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformSecretListResponse call({
    Object? items = const $CopyWithPlaceholder(),
    Object? externalStatuses = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return PlatformSecretListResponse(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformSecretMetadata>?,
      externalStatuses: externalStatuses == const $CopyWithPlaceholder()
          ? _value.externalStatuses
          // ignore: cast_nullable_to_non_nullable
          : externalStatuses as List<PlatformSecretExternalStatus>?,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $PlatformSecretListResponseCopyWith on PlatformSecretListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformSecretListResponse.copyWith(...)` or like so:`instanceOfPlatformSecretListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformSecretListResponseCWProxy get copyWith =>
      _$PlatformSecretListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformSecretListResponse _$PlatformSecretListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformSecretListResponse',
  json,
  ($checkedConvert) {
    final val = PlatformSecretListResponse(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>?)
            ?.map(
              (e) => PlatformSecretMetadata.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      externalStatuses: $checkedConvert(
        'external_statuses',
        (v) => (v as List<dynamic>?)
            ?.map(
              (e) => PlatformSecretExternalStatus.fromJson(
                e as Map<String, dynamic>,
              ),
            )
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'externalStatuses': 'external_statuses',
    'nextCursor': 'next_cursor',
  },
);

Map<String, dynamic> _$PlatformSecretListResponseToJson(
  PlatformSecretListResponse instance,
) => <String, dynamic>{
  'items': ?instance.items?.map((e) => e.toJson()).toList(),
  'external_statuses': ?instance.externalStatuses
      ?.map((e) => e.toJson())
      .toList(),
  'next_cursor': ?instance.nextCursor,
};
