// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_slot_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptSlotListCWProxy {
  PromptSlotList items(List<PromptSlot> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSlotList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSlotList(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSlotList call({List<PromptSlot> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptSlotList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptSlotList.copyWith.fieldName(...)`
class _$PromptSlotListCWProxyImpl implements _$PromptSlotListCWProxy {
  const _$PromptSlotListCWProxyImpl(this._value);

  final PromptSlotList _value;

  @override
  PromptSlotList items(List<PromptSlot> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSlotList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSlotList(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSlotList call({Object? items = const $CopyWithPlaceholder()}) {
    return PromptSlotList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<PromptSlot>,
    );
  }
}

extension $PromptSlotListCopyWith on PromptSlotList {
  /// Returns a callable class that can be used as follows: `instanceOfPromptSlotList.copyWith(...)` or like so:`instanceOfPromptSlotList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptSlotListCWProxy get copyWith => _$PromptSlotListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptSlotList _$PromptSlotListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PromptSlotList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = PromptSlotList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => PromptSlot.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$PromptSlotListToJson(PromptSlotList instance) =>
    <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};
