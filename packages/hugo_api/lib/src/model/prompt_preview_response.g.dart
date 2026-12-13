// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_preview_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptPreviewResponseCWProxy {
  PromptPreviewResponse packSha(String packSha);

  PromptPreviewResponse renderedAt(DateTime? renderedAt);

  PromptPreviewResponse timezone(String? timezone);

  PromptPreviewResponse totalEstimatedTokens(int? totalEstimatedTokens);

  PromptPreviewResponse warnings(List<String>? warnings);

  PromptPreviewResponse blocks(List<PromptBlock> blocks);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptPreviewResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptPreviewResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptPreviewResponse call({
    String packSha,
    DateTime? renderedAt,
    String? timezone,
    int? totalEstimatedTokens,
    List<String>? warnings,
    List<PromptBlock> blocks,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptPreviewResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptPreviewResponse.copyWith.fieldName(...)`
class _$PromptPreviewResponseCWProxyImpl
    implements _$PromptPreviewResponseCWProxy {
  const _$PromptPreviewResponseCWProxyImpl(this._value);

  final PromptPreviewResponse _value;

  @override
  PromptPreviewResponse packSha(String packSha) => this(packSha: packSha);

  @override
  PromptPreviewResponse renderedAt(DateTime? renderedAt) =>
      this(renderedAt: renderedAt);

  @override
  PromptPreviewResponse timezone(String? timezone) => this(timezone: timezone);

  @override
  PromptPreviewResponse totalEstimatedTokens(int? totalEstimatedTokens) =>
      this(totalEstimatedTokens: totalEstimatedTokens);

  @override
  PromptPreviewResponse warnings(List<String>? warnings) =>
      this(warnings: warnings);

  @override
  PromptPreviewResponse blocks(List<PromptBlock> blocks) =>
      this(blocks: blocks);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptPreviewResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptPreviewResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptPreviewResponse call({
    Object? packSha = const $CopyWithPlaceholder(),
    Object? renderedAt = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? totalEstimatedTokens = const $CopyWithPlaceholder(),
    Object? warnings = const $CopyWithPlaceholder(),
    Object? blocks = const $CopyWithPlaceholder(),
  }) {
    return PromptPreviewResponse(
      packSha: packSha == const $CopyWithPlaceholder()
          ? _value.packSha
          // ignore: cast_nullable_to_non_nullable
          : packSha as String,
      renderedAt: renderedAt == const $CopyWithPlaceholder()
          ? _value.renderedAt
          // ignore: cast_nullable_to_non_nullable
          : renderedAt as DateTime?,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String?,
      totalEstimatedTokens: totalEstimatedTokens == const $CopyWithPlaceholder()
          ? _value.totalEstimatedTokens
          // ignore: cast_nullable_to_non_nullable
          : totalEstimatedTokens as int?,
      warnings: warnings == const $CopyWithPlaceholder()
          ? _value.warnings
          // ignore: cast_nullable_to_non_nullable
          : warnings as List<String>?,
      blocks: blocks == const $CopyWithPlaceholder()
          ? _value.blocks
          // ignore: cast_nullable_to_non_nullable
          : blocks as List<PromptBlock>,
    );
  }
}

extension $PromptPreviewResponseCopyWith on PromptPreviewResponse {
  /// Returns a callable class that can be used as follows: `instanceOfPromptPreviewResponse.copyWith(...)` or like so:`instanceOfPromptPreviewResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptPreviewResponseCWProxy get copyWith =>
      _$PromptPreviewResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptPreviewResponse _$PromptPreviewResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PromptPreviewResponse',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['pack_sha', 'blocks']);
    final val = PromptPreviewResponse(
      packSha: $checkedConvert('pack_sha', (v) => v as String),
      renderedAt: $checkedConvert(
        'rendered_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      timezone: $checkedConvert('timezone', (v) => v as String?),
      totalEstimatedTokens: $checkedConvert(
        'total_estimated_tokens',
        (v) => (v as num?)?.toInt(),
      ),
      warnings: $checkedConvert(
        'warnings',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      blocks: $checkedConvert(
        'blocks',
        (v) => (v as List<dynamic>)
            .map((e) => PromptBlock.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'packSha': 'pack_sha',
    'renderedAt': 'rendered_at',
    'totalEstimatedTokens': 'total_estimated_tokens',
  },
);

Map<String, dynamic> _$PromptPreviewResponseToJson(
  PromptPreviewResponse instance,
) => <String, dynamic>{
  'pack_sha': instance.packSha,
  'rendered_at': ?instance.renderedAt?.toIso8601String(),
  'timezone': ?instance.timezone,
  'total_estimated_tokens': ?instance.totalEstimatedTokens,
  'warnings': ?instance.warnings,
  'blocks': instance.blocks.map((e) => e.toJson()).toList(),
};
