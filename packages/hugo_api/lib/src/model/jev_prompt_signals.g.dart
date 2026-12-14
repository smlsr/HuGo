// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'jev_prompt_signals.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$JevPromptSignalsCWProxy {
  JevPromptSignals charCount(int charCount);

  JevPromptSignals estimatedTokens(int estimatedTokens);

  JevPromptSignals complexityTier(JevPromptComplexityTier complexityTier);

  JevPromptSignals cues(List<String> cues);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevPromptSignals(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevPromptSignals(...).copyWith(id: 12, name: "My name")
  /// ````
  JevPromptSignals call({
    int charCount,
    int estimatedTokens,
    JevPromptComplexityTier complexityTier,
    List<String> cues,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfJevPromptSignals.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfJevPromptSignals.copyWith.fieldName(...)`
class _$JevPromptSignalsCWProxyImpl implements _$JevPromptSignalsCWProxy {
  const _$JevPromptSignalsCWProxyImpl(this._value);

  final JevPromptSignals _value;

  @override
  JevPromptSignals charCount(int charCount) => this(charCount: charCount);

  @override
  JevPromptSignals estimatedTokens(int estimatedTokens) =>
      this(estimatedTokens: estimatedTokens);

  @override
  JevPromptSignals complexityTier(JevPromptComplexityTier complexityTier) =>
      this(complexityTier: complexityTier);

  @override
  JevPromptSignals cues(List<String> cues) => this(cues: cues);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevPromptSignals(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevPromptSignals(...).copyWith(id: 12, name: "My name")
  /// ````
  JevPromptSignals call({
    Object? charCount = const $CopyWithPlaceholder(),
    Object? estimatedTokens = const $CopyWithPlaceholder(),
    Object? complexityTier = const $CopyWithPlaceholder(),
    Object? cues = const $CopyWithPlaceholder(),
  }) {
    return JevPromptSignals(
      charCount: charCount == const $CopyWithPlaceholder()
          ? _value.charCount
          // ignore: cast_nullable_to_non_nullable
          : charCount as int,
      estimatedTokens: estimatedTokens == const $CopyWithPlaceholder()
          ? _value.estimatedTokens
          // ignore: cast_nullable_to_non_nullable
          : estimatedTokens as int,
      complexityTier: complexityTier == const $CopyWithPlaceholder()
          ? _value.complexityTier
          // ignore: cast_nullable_to_non_nullable
          : complexityTier as JevPromptComplexityTier,
      cues: cues == const $CopyWithPlaceholder()
          ? _value.cues
          // ignore: cast_nullable_to_non_nullable
          : cues as List<String>,
    );
  }
}

extension $JevPromptSignalsCopyWith on JevPromptSignals {
  /// Returns a callable class that can be used as follows: `instanceOfJevPromptSignals.copyWith(...)` or like so:`instanceOfJevPromptSignals.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$JevPromptSignalsCWProxy get copyWith => _$JevPromptSignalsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

JevPromptSignals _$JevPromptSignalsFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'JevPromptSignals',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'char_count',
            'estimated_tokens',
            'complexity_tier',
            'cues',
          ],
        );
        final val = JevPromptSignals(
          charCount: $checkedConvert('char_count', (v) => (v as num).toInt()),
          estimatedTokens: $checkedConvert(
            'estimated_tokens',
            (v) => (v as num).toInt(),
          ),
          complexityTier: $checkedConvert(
            'complexity_tier',
            (v) => $enumDecode(_$JevPromptComplexityTierEnumMap, v),
          ),
          cues: $checkedConvert(
            'cues',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'charCount': 'char_count',
        'estimatedTokens': 'estimated_tokens',
        'complexityTier': 'complexity_tier',
      },
    );

Map<String, dynamic> _$JevPromptSignalsToJson(
  JevPromptSignals instance,
) => <String, dynamic>{
  'char_count': instance.charCount,
  'estimated_tokens': instance.estimatedTokens,
  'complexity_tier': _$JevPromptComplexityTierEnumMap[instance.complexityTier]!,
  'cues': instance.cues,
};

const _$JevPromptComplexityTierEnumMap = {
  JevPromptComplexityTier.JevPromptComplexityTierSimple: 'simple',
  JevPromptComplexityTier.JevPromptComplexityTierMedium: 'medium',
  JevPromptComplexityTier.JevPromptComplexityTierComplex: 'complex',
};
