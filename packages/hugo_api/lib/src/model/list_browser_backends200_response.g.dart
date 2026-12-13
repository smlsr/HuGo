// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_browser_backends200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListBrowserBackends200ResponseCWProxy {
  ListBrowserBackends200Response items(List<BrowserBackend> items);

  ListBrowserBackends200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListBrowserBackends200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListBrowserBackends200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListBrowserBackends200Response call({
    List<BrowserBackend> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListBrowserBackends200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListBrowserBackends200Response.copyWith.fieldName(...)`
class _$ListBrowserBackends200ResponseCWProxyImpl
    implements _$ListBrowserBackends200ResponseCWProxy {
  const _$ListBrowserBackends200ResponseCWProxyImpl(this._value);

  final ListBrowserBackends200Response _value;

  @override
  ListBrowserBackends200Response items(List<BrowserBackend> items) =>
      this(items: items);

  @override
  ListBrowserBackends200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListBrowserBackends200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListBrowserBackends200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListBrowserBackends200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListBrowserBackends200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<BrowserBackend>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListBrowserBackends200ResponseCopyWith
    on ListBrowserBackends200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListBrowserBackends200Response.copyWith(...)` or like so:`instanceOfListBrowserBackends200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListBrowserBackends200ResponseCWProxy get copyWith =>
      _$ListBrowserBackends200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListBrowserBackends200Response _$ListBrowserBackends200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListBrowserBackends200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListBrowserBackends200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => BrowserBackend.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListBrowserBackends200ResponseToJson(
  ListBrowserBackends200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
