// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'usage_token_counts.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UsageTokenCountsCWProxy {
  UsageTokenCounts inputTokens(int inputTokens);

  UsageTokenCounts uncachedInputTokens(int uncachedInputTokens);

  UsageTokenCounts cacheReadTokens(int cacheReadTokens);

  UsageTokenCounts cacheWriteTokens(int cacheWriteTokens);

  UsageTokenCounts outputTokens(int outputTokens);

  UsageTokenCounts reasoningTokens(int reasoningTokens);

  UsageTokenCounts totalTokens(int totalTokens);

  UsageTokenCounts embeddingTokens(int? embeddingTokens);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageTokenCounts(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageTokenCounts(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageTokenCounts call({
    int inputTokens,
    int uncachedInputTokens,
    int cacheReadTokens,
    int cacheWriteTokens,
    int outputTokens,
    int reasoningTokens,
    int totalTokens,
    int? embeddingTokens,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUsageTokenCounts.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUsageTokenCounts.copyWith.fieldName(...)`
class _$UsageTokenCountsCWProxyImpl implements _$UsageTokenCountsCWProxy {
  const _$UsageTokenCountsCWProxyImpl(this._value);

  final UsageTokenCounts _value;

  @override
  UsageTokenCounts inputTokens(int inputTokens) =>
      this(inputTokens: inputTokens);

  @override
  UsageTokenCounts uncachedInputTokens(int uncachedInputTokens) =>
      this(uncachedInputTokens: uncachedInputTokens);

  @override
  UsageTokenCounts cacheReadTokens(int cacheReadTokens) =>
      this(cacheReadTokens: cacheReadTokens);

  @override
  UsageTokenCounts cacheWriteTokens(int cacheWriteTokens) =>
      this(cacheWriteTokens: cacheWriteTokens);

  @override
  UsageTokenCounts outputTokens(int outputTokens) =>
      this(outputTokens: outputTokens);

  @override
  UsageTokenCounts reasoningTokens(int reasoningTokens) =>
      this(reasoningTokens: reasoningTokens);

  @override
  UsageTokenCounts totalTokens(int totalTokens) =>
      this(totalTokens: totalTokens);

  @override
  UsageTokenCounts embeddingTokens(int? embeddingTokens) =>
      this(embeddingTokens: embeddingTokens);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageTokenCounts(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageTokenCounts(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageTokenCounts call({
    Object? inputTokens = const $CopyWithPlaceholder(),
    Object? uncachedInputTokens = const $CopyWithPlaceholder(),
    Object? cacheReadTokens = const $CopyWithPlaceholder(),
    Object? cacheWriteTokens = const $CopyWithPlaceholder(),
    Object? outputTokens = const $CopyWithPlaceholder(),
    Object? reasoningTokens = const $CopyWithPlaceholder(),
    Object? totalTokens = const $CopyWithPlaceholder(),
    Object? embeddingTokens = const $CopyWithPlaceholder(),
  }) {
    return UsageTokenCounts(
      inputTokens: inputTokens == const $CopyWithPlaceholder()
          ? _value.inputTokens
          // ignore: cast_nullable_to_non_nullable
          : inputTokens as int,
      uncachedInputTokens: uncachedInputTokens == const $CopyWithPlaceholder()
          ? _value.uncachedInputTokens
          // ignore: cast_nullable_to_non_nullable
          : uncachedInputTokens as int,
      cacheReadTokens: cacheReadTokens == const $CopyWithPlaceholder()
          ? _value.cacheReadTokens
          // ignore: cast_nullable_to_non_nullable
          : cacheReadTokens as int,
      cacheWriteTokens: cacheWriteTokens == const $CopyWithPlaceholder()
          ? _value.cacheWriteTokens
          // ignore: cast_nullable_to_non_nullable
          : cacheWriteTokens as int,
      outputTokens: outputTokens == const $CopyWithPlaceholder()
          ? _value.outputTokens
          // ignore: cast_nullable_to_non_nullable
          : outputTokens as int,
      reasoningTokens: reasoningTokens == const $CopyWithPlaceholder()
          ? _value.reasoningTokens
          // ignore: cast_nullable_to_non_nullable
          : reasoningTokens as int,
      totalTokens: totalTokens == const $CopyWithPlaceholder()
          ? _value.totalTokens
          // ignore: cast_nullable_to_non_nullable
          : totalTokens as int,
      embeddingTokens: embeddingTokens == const $CopyWithPlaceholder()
          ? _value.embeddingTokens
          // ignore: cast_nullable_to_non_nullable
          : embeddingTokens as int?,
    );
  }
}

extension $UsageTokenCountsCopyWith on UsageTokenCounts {
  /// Returns a callable class that can be used as follows: `instanceOfUsageTokenCounts.copyWith(...)` or like so:`instanceOfUsageTokenCounts.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UsageTokenCountsCWProxy get copyWith => _$UsageTokenCountsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UsageTokenCounts _$UsageTokenCountsFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UsageTokenCounts',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'input_tokens',
        'uncached_input_tokens',
        'cache_read_tokens',
        'cache_write_tokens',
        'output_tokens',
        'reasoning_tokens',
        'total_tokens',
      ],
    );
    final val = UsageTokenCounts(
      inputTokens: $checkedConvert('input_tokens', (v) => (v as num).toInt()),
      uncachedInputTokens: $checkedConvert(
        'uncached_input_tokens',
        (v) => (v as num).toInt(),
      ),
      cacheReadTokens: $checkedConvert(
        'cache_read_tokens',
        (v) => (v as num).toInt(),
      ),
      cacheWriteTokens: $checkedConvert(
        'cache_write_tokens',
        (v) => (v as num).toInt(),
      ),
      outputTokens: $checkedConvert('output_tokens', (v) => (v as num).toInt()),
      reasoningTokens: $checkedConvert(
        'reasoning_tokens',
        (v) => (v as num).toInt(),
      ),
      totalTokens: $checkedConvert('total_tokens', (v) => (v as num).toInt()),
      embeddingTokens: $checkedConvert(
        'embedding_tokens',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'inputTokens': 'input_tokens',
    'uncachedInputTokens': 'uncached_input_tokens',
    'cacheReadTokens': 'cache_read_tokens',
    'cacheWriteTokens': 'cache_write_tokens',
    'outputTokens': 'output_tokens',
    'reasoningTokens': 'reasoning_tokens',
    'totalTokens': 'total_tokens',
    'embeddingTokens': 'embedding_tokens',
  },
);

Map<String, dynamic> _$UsageTokenCountsToJson(UsageTokenCounts instance) =>
    <String, dynamic>{
      'input_tokens': instance.inputTokens,
      'uncached_input_tokens': instance.uncachedInputTokens,
      'cache_read_tokens': instance.cacheReadTokens,
      'cache_write_tokens': instance.cacheWriteTokens,
      'output_tokens': instance.outputTokens,
      'reasoning_tokens': instance.reasoningTokens,
      'total_tokens': instance.totalTokens,
      'embedding_tokens': ?instance.embeddingTokens,
    };
