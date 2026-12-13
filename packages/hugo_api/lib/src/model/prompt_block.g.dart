// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_block.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptBlockCWProxy {
  PromptBlock slotId(String slotId);

  PromptBlock placement(PromptPlacement placement);

  PromptBlock text(String? text);

  PromptBlock bytes(int? bytes);

  PromptBlock estimatedTokens(int? estimatedTokens);

  PromptBlock truncated(bool? truncated);

  PromptBlock redactions(int? redactions);

  PromptBlock checksum(String? checksum);

  PromptBlock layers(List<PromptLayer>? layers);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptBlock(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptBlock(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptBlock call({
    String slotId,
    PromptPlacement placement,
    String? text,
    int? bytes,
    int? estimatedTokens,
    bool? truncated,
    int? redactions,
    String? checksum,
    List<PromptLayer>? layers,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptBlock.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptBlock.copyWith.fieldName(...)`
class _$PromptBlockCWProxyImpl implements _$PromptBlockCWProxy {
  const _$PromptBlockCWProxyImpl(this._value);

  final PromptBlock _value;

  @override
  PromptBlock slotId(String slotId) => this(slotId: slotId);

  @override
  PromptBlock placement(PromptPlacement placement) =>
      this(placement: placement);

  @override
  PromptBlock text(String? text) => this(text: text);

  @override
  PromptBlock bytes(int? bytes) => this(bytes: bytes);

  @override
  PromptBlock estimatedTokens(int? estimatedTokens) =>
      this(estimatedTokens: estimatedTokens);

  @override
  PromptBlock truncated(bool? truncated) => this(truncated: truncated);

  @override
  PromptBlock redactions(int? redactions) => this(redactions: redactions);

  @override
  PromptBlock checksum(String? checksum) => this(checksum: checksum);

  @override
  PromptBlock layers(List<PromptLayer>? layers) => this(layers: layers);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptBlock(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptBlock(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptBlock call({
    Object? slotId = const $CopyWithPlaceholder(),
    Object? placement = const $CopyWithPlaceholder(),
    Object? text = const $CopyWithPlaceholder(),
    Object? bytes = const $CopyWithPlaceholder(),
    Object? estimatedTokens = const $CopyWithPlaceholder(),
    Object? truncated = const $CopyWithPlaceholder(),
    Object? redactions = const $CopyWithPlaceholder(),
    Object? checksum = const $CopyWithPlaceholder(),
    Object? layers = const $CopyWithPlaceholder(),
  }) {
    return PromptBlock(
      slotId: slotId == const $CopyWithPlaceholder()
          ? _value.slotId
          // ignore: cast_nullable_to_non_nullable
          : slotId as String,
      placement: placement == const $CopyWithPlaceholder()
          ? _value.placement
          // ignore: cast_nullable_to_non_nullable
          : placement as PromptPlacement,
      text: text == const $CopyWithPlaceholder()
          ? _value.text
          // ignore: cast_nullable_to_non_nullable
          : text as String?,
      bytes: bytes == const $CopyWithPlaceholder()
          ? _value.bytes
          // ignore: cast_nullable_to_non_nullable
          : bytes as int?,
      estimatedTokens: estimatedTokens == const $CopyWithPlaceholder()
          ? _value.estimatedTokens
          // ignore: cast_nullable_to_non_nullable
          : estimatedTokens as int?,
      truncated: truncated == const $CopyWithPlaceholder()
          ? _value.truncated
          // ignore: cast_nullable_to_non_nullable
          : truncated as bool?,
      redactions: redactions == const $CopyWithPlaceholder()
          ? _value.redactions
          // ignore: cast_nullable_to_non_nullable
          : redactions as int?,
      checksum: checksum == const $CopyWithPlaceholder()
          ? _value.checksum
          // ignore: cast_nullable_to_non_nullable
          : checksum as String?,
      layers: layers == const $CopyWithPlaceholder()
          ? _value.layers
          // ignore: cast_nullable_to_non_nullable
          : layers as List<PromptLayer>?,
    );
  }
}

extension $PromptBlockCopyWith on PromptBlock {
  /// Returns a callable class that can be used as follows: `instanceOfPromptBlock.copyWith(...)` or like so:`instanceOfPromptBlock.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptBlockCWProxy get copyWith => _$PromptBlockCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptBlock _$PromptBlockFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PromptBlock',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['slot_id', 'placement']);
    final val = PromptBlock(
      slotId: $checkedConvert('slot_id', (v) => v as String),
      placement: $checkedConvert(
        'placement',
        (v) => $enumDecode(_$PromptPlacementEnumMap, v),
      ),
      text: $checkedConvert('text', (v) => v as String?),
      bytes: $checkedConvert('bytes', (v) => (v as num?)?.toInt()),
      estimatedTokens: $checkedConvert(
        'estimated_tokens',
        (v) => (v as num?)?.toInt(),
      ),
      truncated: $checkedConvert('truncated', (v) => v as bool?),
      redactions: $checkedConvert('redactions', (v) => (v as num?)?.toInt()),
      checksum: $checkedConvert('checksum', (v) => v as String?),
      layers: $checkedConvert(
        'layers',
        (v) => (v as List<dynamic>?)
            ?.map((e) => PromptLayer.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'slotId': 'slot_id',
    'estimatedTokens': 'estimated_tokens',
  },
);

Map<String, dynamic> _$PromptBlockToJson(PromptBlock instance) =>
    <String, dynamic>{
      'slot_id': instance.slotId,
      'placement': _$PromptPlacementEnumMap[instance.placement]!,
      'text': ?instance.text,
      'bytes': ?instance.bytes,
      'estimated_tokens': ?instance.estimatedTokens,
      'truncated': ?instance.truncated,
      'redactions': ?instance.redactions,
      'checksum': ?instance.checksum,
      'layers': ?instance.layers?.map((e) => e.toJson()).toList(),
    };

const _$PromptPlacementEnumMap = {
  PromptPlacement.systemStable: 'system_stable',
  PromptPlacement.systemVolatile: 'system_volatile',
  PromptPlacement.userPrefix: 'user_prefix',
  PromptPlacement.userSuffix: 'user_suffix',
  PromptPlacement.sideSystem: 'side_system',
  PromptPlacement.sideUser: 'side_user',
};
