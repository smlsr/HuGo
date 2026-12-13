// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_hints.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptHintsCWProxy {
  PromptHints approxTokens(int? approxTokens);

  PromptHints attachmentCount(int? attachmentCount);

  PromptHints hasImages(bool? hasImages);

  PromptHints requiresTools(bool? requiresTools);

  PromptHints requiresVision(bool? requiresVision);

  PromptHints recentTurnCount(int? recentTurnCount);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptHints(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptHints(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptHints call({
    int? approxTokens,
    int? attachmentCount,
    bool? hasImages,
    bool? requiresTools,
    bool? requiresVision,
    int? recentTurnCount,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptHints.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptHints.copyWith.fieldName(...)`
class _$PromptHintsCWProxyImpl implements _$PromptHintsCWProxy {
  const _$PromptHintsCWProxyImpl(this._value);

  final PromptHints _value;

  @override
  PromptHints approxTokens(int? approxTokens) =>
      this(approxTokens: approxTokens);

  @override
  PromptHints attachmentCount(int? attachmentCount) =>
      this(attachmentCount: attachmentCount);

  @override
  PromptHints hasImages(bool? hasImages) => this(hasImages: hasImages);

  @override
  PromptHints requiresTools(bool? requiresTools) =>
      this(requiresTools: requiresTools);

  @override
  PromptHints requiresVision(bool? requiresVision) =>
      this(requiresVision: requiresVision);

  @override
  PromptHints recentTurnCount(int? recentTurnCount) =>
      this(recentTurnCount: recentTurnCount);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptHints(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptHints(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptHints call({
    Object? approxTokens = const $CopyWithPlaceholder(),
    Object? attachmentCount = const $CopyWithPlaceholder(),
    Object? hasImages = const $CopyWithPlaceholder(),
    Object? requiresTools = const $CopyWithPlaceholder(),
    Object? requiresVision = const $CopyWithPlaceholder(),
    Object? recentTurnCount = const $CopyWithPlaceholder(),
  }) {
    return PromptHints(
      approxTokens: approxTokens == const $CopyWithPlaceholder()
          ? _value.approxTokens
          // ignore: cast_nullable_to_non_nullable
          : approxTokens as int?,
      attachmentCount: attachmentCount == const $CopyWithPlaceholder()
          ? _value.attachmentCount
          // ignore: cast_nullable_to_non_nullable
          : attachmentCount as int?,
      hasImages: hasImages == const $CopyWithPlaceholder()
          ? _value.hasImages
          // ignore: cast_nullable_to_non_nullable
          : hasImages as bool?,
      requiresTools: requiresTools == const $CopyWithPlaceholder()
          ? _value.requiresTools
          // ignore: cast_nullable_to_non_nullable
          : requiresTools as bool?,
      requiresVision: requiresVision == const $CopyWithPlaceholder()
          ? _value.requiresVision
          // ignore: cast_nullable_to_non_nullable
          : requiresVision as bool?,
      recentTurnCount: recentTurnCount == const $CopyWithPlaceholder()
          ? _value.recentTurnCount
          // ignore: cast_nullable_to_non_nullable
          : recentTurnCount as int?,
    );
  }
}

extension $PromptHintsCopyWith on PromptHints {
  /// Returns a callable class that can be used as follows: `instanceOfPromptHints.copyWith(...)` or like so:`instanceOfPromptHints.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptHintsCWProxy get copyWith => _$PromptHintsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptHints _$PromptHintsFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PromptHints',
  json,
  ($checkedConvert) {
    final val = PromptHints(
      approxTokens: $checkedConvert(
        'approx_tokens',
        (v) => (v as num?)?.toInt(),
      ),
      attachmentCount: $checkedConvert(
        'attachment_count',
        (v) => (v as num?)?.toInt(),
      ),
      hasImages: $checkedConvert('has_images', (v) => v as bool?),
      requiresTools: $checkedConvert('requires_tools', (v) => v as bool?),
      requiresVision: $checkedConvert('requires_vision', (v) => v as bool?),
      recentTurnCount: $checkedConvert(
        'recent_turn_count',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'approxTokens': 'approx_tokens',
    'attachmentCount': 'attachment_count',
    'hasImages': 'has_images',
    'requiresTools': 'requires_tools',
    'requiresVision': 'requires_vision',
    'recentTurnCount': 'recent_turn_count',
  },
);

Map<String, dynamic> _$PromptHintsToJson(PromptHints instance) =>
    <String, dynamic>{
      'approx_tokens': ?instance.approxTokens,
      'attachment_count': ?instance.attachmentCount,
      'has_images': ?instance.hasImages,
      'requires_tools': ?instance.requiresTools,
      'requires_vision': ?instance.requiresVision,
      'recent_turn_count': ?instance.recentTurnCount,
    };
