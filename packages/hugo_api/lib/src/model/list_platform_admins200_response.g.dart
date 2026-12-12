// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_platform_admins200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListPlatformAdmins200ResponseCWProxy {
  ListPlatformAdmins200Response items(List<PlatformAdminRecord>? items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPlatformAdmins200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPlatformAdmins200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPlatformAdmins200Response call({List<PlatformAdminRecord>? items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListPlatformAdmins200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListPlatformAdmins200Response.copyWith.fieldName(...)`
class _$ListPlatformAdmins200ResponseCWProxyImpl
    implements _$ListPlatformAdmins200ResponseCWProxy {
  const _$ListPlatformAdmins200ResponseCWProxyImpl(this._value);

  final ListPlatformAdmins200Response _value;

  @override
  ListPlatformAdmins200Response items(List<PlatformAdminRecord>? items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListPlatformAdmins200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListPlatformAdmins200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListPlatformAdmins200Response call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return ListPlatformAdmins200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PlatformAdminRecord>?,
    );
  }
}

extension $ListPlatformAdmins200ResponseCopyWith
    on ListPlatformAdmins200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListPlatformAdmins200Response.copyWith(...)` or like so:`instanceOfListPlatformAdmins200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListPlatformAdmins200ResponseCWProxy get copyWith =>
      _$ListPlatformAdmins200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListPlatformAdmins200Response _$ListPlatformAdmins200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListPlatformAdmins200Response', json, ($checkedConvert) {
  final val = ListPlatformAdmins200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>?)
          ?.map((e) => PlatformAdminRecord.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$ListPlatformAdmins200ResponseToJson(
  ListPlatformAdmins200Response instance,
) => <String, dynamic>{
  'items': ?instance.items?.map((e) => e.toJson()).toList(),
};
