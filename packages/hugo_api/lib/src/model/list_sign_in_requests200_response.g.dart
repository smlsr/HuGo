// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_sign_in_requests200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListSignInRequests200ResponseCWProxy {
  ListSignInRequests200Response items(List<SignInRequest> items);

  ListSignInRequests200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSignInRequests200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSignInRequests200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSignInRequests200Response call({
    List<SignInRequest> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListSignInRequests200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListSignInRequests200Response.copyWith.fieldName(...)`
class _$ListSignInRequests200ResponseCWProxyImpl
    implements _$ListSignInRequests200ResponseCWProxy {
  const _$ListSignInRequests200ResponseCWProxyImpl(this._value);

  final ListSignInRequests200Response _value;

  @override
  ListSignInRequests200Response items(List<SignInRequest> items) =>
      this(items: items);

  @override
  ListSignInRequests200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListSignInRequests200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListSignInRequests200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListSignInRequests200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListSignInRequests200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<SignInRequest>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListSignInRequests200ResponseCopyWith
    on ListSignInRequests200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListSignInRequests200Response.copyWith(...)` or like so:`instanceOfListSignInRequests200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListSignInRequests200ResponseCWProxy get copyWith =>
      _$ListSignInRequests200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListSignInRequests200Response _$ListSignInRequests200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListSignInRequests200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListSignInRequests200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => SignInRequest.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListSignInRequests200ResponseToJson(
  ListSignInRequests200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
