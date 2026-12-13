// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestListCWProxy {
  ReauthRequestList items(List<ReauthRequest> items);

  ReauthRequestList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestList(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestList call({List<ReauthRequest> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequestList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequestList.copyWith.fieldName(...)`
class _$ReauthRequestListCWProxyImpl implements _$ReauthRequestListCWProxy {
  const _$ReauthRequestListCWProxyImpl(this._value);

  final ReauthRequestList _value;

  @override
  ReauthRequestList items(List<ReauthRequest> items) => this(items: items);

  @override
  ReauthRequestList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestList(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequestList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ReauthRequest>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ReauthRequestListCopyWith on ReauthRequestList {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequestList.copyWith(...)` or like so:`instanceOfReauthRequestList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestListCWProxy get copyWith =>
      _$ReauthRequestListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequestList _$ReauthRequestListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ReauthRequestList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = ReauthRequestList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => ReauthRequest.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ReauthRequestListToJson(ReauthRequestList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
