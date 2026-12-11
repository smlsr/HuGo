// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_approvals200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListApprovals200ResponseCWProxy {
  ListApprovals200Response items(List<Approval> items);

  ListApprovals200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListApprovals200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListApprovals200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListApprovals200Response call({List<Approval> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListApprovals200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListApprovals200Response.copyWith.fieldName(...)`
class _$ListApprovals200ResponseCWProxyImpl
    implements _$ListApprovals200ResponseCWProxy {
  const _$ListApprovals200ResponseCWProxyImpl(this._value);

  final ListApprovals200Response _value;

  @override
  ListApprovals200Response items(List<Approval> items) => this(items: items);

  @override
  ListApprovals200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListApprovals200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListApprovals200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListApprovals200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListApprovals200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Approval>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListApprovals200ResponseCopyWith on ListApprovals200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListApprovals200Response.copyWith(...)` or like so:`instanceOfListApprovals200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListApprovals200ResponseCWProxy get copyWith =>
      _$ListApprovals200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListApprovals200Response _$ListApprovals200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ListApprovals200Response', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = ListApprovals200Response(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Approval.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ListApprovals200ResponseToJson(
  ListApprovals200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};
