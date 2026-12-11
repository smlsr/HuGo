// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_installed_plugins200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListInstalledPlugins200ResponseCWProxy {
  ListInstalledPlugins200Response items(List<PluginInstall> items);

  ListInstalledPlugins200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListInstalledPlugins200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListInstalledPlugins200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListInstalledPlugins200Response call({
    List<PluginInstall> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListInstalledPlugins200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListInstalledPlugins200Response.copyWith.fieldName(...)`
class _$ListInstalledPlugins200ResponseCWProxyImpl
    implements _$ListInstalledPlugins200ResponseCWProxy {
  const _$ListInstalledPlugins200ResponseCWProxyImpl(this._value);

  final ListInstalledPlugins200Response _value;

  @override
  ListInstalledPlugins200Response items(List<PluginInstall> items) =>
      this(items: items);

  @override
  ListInstalledPlugins200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListInstalledPlugins200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListInstalledPlugins200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListInstalledPlugins200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListInstalledPlugins200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PluginInstall>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListInstalledPlugins200ResponseCopyWith
    on ListInstalledPlugins200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListInstalledPlugins200Response.copyWith(...)` or like so:`instanceOfListInstalledPlugins200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListInstalledPlugins200ResponseCWProxy get copyWith =>
      _$ListInstalledPlugins200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListInstalledPlugins200Response _$ListInstalledPlugins200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListInstalledPlugins200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListInstalledPlugins200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => PluginInstall.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListInstalledPlugins200ResponseToJson(
  ListInstalledPlugins200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
