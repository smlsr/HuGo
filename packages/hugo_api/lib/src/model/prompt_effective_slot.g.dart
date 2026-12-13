// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_effective_slot.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptEffectiveSlotCWProxy {
  PromptEffectiveSlot slotId(String slotId);

  PromptEffectiveSlot placement(PromptPlacement? placement);

  PromptEffectiveSlot locked(bool? locked);

  PromptEffectiveSlot layers(List<PromptLayer> layers);

  PromptEffectiveSlot template(String? template);

  PromptEffectiveSlot checksum(String? checksum);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptEffectiveSlot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptEffectiveSlot(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptEffectiveSlot call({
    String slotId,
    PromptPlacement? placement,
    bool? locked,
    List<PromptLayer> layers,
    String? template,
    String? checksum,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptEffectiveSlot.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptEffectiveSlot.copyWith.fieldName(...)`
class _$PromptEffectiveSlotCWProxyImpl implements _$PromptEffectiveSlotCWProxy {
  const _$PromptEffectiveSlotCWProxyImpl(this._value);

  final PromptEffectiveSlot _value;

  @override
  PromptEffectiveSlot slotId(String slotId) => this(slotId: slotId);

  @override
  PromptEffectiveSlot placement(PromptPlacement? placement) =>
      this(placement: placement);

  @override
  PromptEffectiveSlot locked(bool? locked) => this(locked: locked);

  @override
  PromptEffectiveSlot layers(List<PromptLayer> layers) => this(layers: layers);

  @override
  PromptEffectiveSlot template(String? template) => this(template: template);

  @override
  PromptEffectiveSlot checksum(String? checksum) => this(checksum: checksum);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptEffectiveSlot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptEffectiveSlot(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptEffectiveSlot call({
    Object? slotId = const $CopyWithPlaceholder(),
    Object? placement = const $CopyWithPlaceholder(),
    Object? locked = const $CopyWithPlaceholder(),
    Object? layers = const $CopyWithPlaceholder(),
    Object? template = const $CopyWithPlaceholder(),
    Object? checksum = const $CopyWithPlaceholder(),
  }) {
    return PromptEffectiveSlot(
      slotId: slotId == const $CopyWithPlaceholder()
          ? _value.slotId
          // ignore: cast_nullable_to_non_nullable
          : slotId as String,
      placement: placement == const $CopyWithPlaceholder()
          ? _value.placement
          // ignore: cast_nullable_to_non_nullable
          : placement as PromptPlacement?,
      locked: locked == const $CopyWithPlaceholder()
          ? _value.locked
          // ignore: cast_nullable_to_non_nullable
          : locked as bool?,
      layers: layers == const $CopyWithPlaceholder()
          ? _value.layers
          // ignore: cast_nullable_to_non_nullable
          : layers as List<PromptLayer>,
      template: template == const $CopyWithPlaceholder()
          ? _value.template
          // ignore: cast_nullable_to_non_nullable
          : template as String?,
      checksum: checksum == const $CopyWithPlaceholder()
          ? _value.checksum
          // ignore: cast_nullable_to_non_nullable
          : checksum as String?,
    );
  }
}

extension $PromptEffectiveSlotCopyWith on PromptEffectiveSlot {
  /// Returns a callable class that can be used as follows: `instanceOfPromptEffectiveSlot.copyWith(...)` or like so:`instanceOfPromptEffectiveSlot.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptEffectiveSlotCWProxy get copyWith =>
      _$PromptEffectiveSlotCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptEffectiveSlot _$PromptEffectiveSlotFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PromptEffectiveSlot', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['slot_id', 'layers']);
      final val = PromptEffectiveSlot(
        slotId: $checkedConvert('slot_id', (v) => v as String),
        placement: $checkedConvert(
          'placement',
          (v) => $enumDecodeNullable(_$PromptPlacementEnumMap, v),
        ),
        locked: $checkedConvert('locked', (v) => v as bool?),
        layers: $checkedConvert(
          'layers',
          (v) => (v as List<dynamic>)
              .map((e) => PromptLayer.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        template: $checkedConvert('template', (v) => v as String?),
        checksum: $checkedConvert('checksum', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'slotId': 'slot_id'});

Map<String, dynamic> _$PromptEffectiveSlotToJson(
  PromptEffectiveSlot instance,
) => <String, dynamic>{
  'slot_id': instance.slotId,
  'placement': ?_$PromptPlacementEnumMap[instance.placement],
  'locked': ?instance.locked,
  'layers': instance.layers.map((e) => e.toJson()).toList(),
  'template': ?instance.template,
  'checksum': ?instance.checksum,
};

const _$PromptPlacementEnumMap = {
  PromptPlacement.systemStable: 'system_stable',
  PromptPlacement.systemVolatile: 'system_volatile',
  PromptPlacement.userPrefix: 'user_prefix',
  PromptPlacement.userSuffix: 'user_suffix',
  PromptPlacement.sideSystem: 'side_system',
  PromptPlacement.sideUser: 'side_user',
};
