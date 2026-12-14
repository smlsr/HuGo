// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'jev_routing_profile_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$JevRoutingProfileListResponseCWProxy {
  JevRoutingProfileListResponse items(List<JevRoutingProfile> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevRoutingProfileListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevRoutingProfileListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  JevRoutingProfileListResponse call({List<JevRoutingProfile> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfJevRoutingProfileListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfJevRoutingProfileListResponse.copyWith.fieldName(...)`
class _$JevRoutingProfileListResponseCWProxyImpl
    implements _$JevRoutingProfileListResponseCWProxy {
  const _$JevRoutingProfileListResponseCWProxyImpl(this._value);

  final JevRoutingProfileListResponse _value;

  @override
  JevRoutingProfileListResponse items(List<JevRoutingProfile> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevRoutingProfileListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevRoutingProfileListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  JevRoutingProfileListResponse call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return JevRoutingProfileListResponse(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<JevRoutingProfile>,
    );
  }
}

extension $JevRoutingProfileListResponseCopyWith
    on JevRoutingProfileListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfJevRoutingProfileListResponse.copyWith(...)` or like so:`instanceOfJevRoutingProfileListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$JevRoutingProfileListResponseCWProxy get copyWith =>
      _$JevRoutingProfileListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

JevRoutingProfileListResponse _$JevRoutingProfileListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('JevRoutingProfileListResponse', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = JevRoutingProfileListResponse(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => JevRoutingProfile.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$JevRoutingProfileListResponseToJson(
  JevRoutingProfileListResponse instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
