// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run_transfer_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunTransferListCWProxy {
  RunTransferList items(List<RunTransfer> items);

  RunTransferList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunTransferList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunTransferList(...).copyWith(id: 12, name: "My name")
  /// ````
  RunTransferList call({List<RunTransfer> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRunTransferList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRunTransferList.copyWith.fieldName(...)`
class _$RunTransferListCWProxyImpl implements _$RunTransferListCWProxy {
  const _$RunTransferListCWProxyImpl(this._value);

  final RunTransferList _value;

  @override
  RunTransferList items(List<RunTransfer> items) => this(items: items);

  @override
  RunTransferList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunTransferList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunTransferList(...).copyWith(id: 12, name: "My name")
  /// ````
  RunTransferList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return RunTransferList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<RunTransfer>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $RunTransferListCopyWith on RunTransferList {
  /// Returns a callable class that can be used as follows: `instanceOfRunTransferList.copyWith(...)` or like so:`instanceOfRunTransferList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunTransferListCWProxy get copyWith => _$RunTransferListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RunTransferList _$RunTransferListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('RunTransferList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = RunTransferList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => RunTransfer.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$RunTransferListToJson(RunTransferList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };
