// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'peer_request_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PeerRequestListCWProxy {
  PeerRequestList items(List<PeerRequest> items);

  PeerRequestList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerRequestList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerRequestList(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerRequestList call({List<PeerRequest> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPeerRequestList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPeerRequestList.copyWith.fieldName(...)`
class _$PeerRequestListCWProxyImpl implements _$PeerRequestListCWProxy {
  const _$PeerRequestListCWProxyImpl(this._value);

  final PeerRequestList _value;

  @override
  PeerRequestList items(List<PeerRequest> items) => this(items: items);

  @override
  PeerRequestList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PeerRequestList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PeerRequestList(...).copyWith(id: 12, name: "My name")
  /// ````
  PeerRequestList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return PeerRequestList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PeerRequest>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $PeerRequestListCopyWith on PeerRequestList {
  /// Returns a callable class that can be used as follows: `instanceOfPeerRequestList.copyWith(...)` or like so:`instanceOfPeerRequestList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PeerRequestListCWProxy get copyWith => _$PeerRequestListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PeerRequestList _$PeerRequestListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PeerRequestList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = PeerRequestList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => PeerRequest.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$PeerRequestListToJson(PeerRequestList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
