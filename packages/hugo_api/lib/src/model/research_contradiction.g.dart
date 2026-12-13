// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'research_contradiction.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ResearchContradictionCWProxy {
  ResearchContradiction topic(String topic);

  ResearchContradiction claimA(String claimA);

  ResearchContradiction sourceA(String sourceA);

  ResearchContradiction claimB(String claimB);

  ResearchContradiction sourceB(String sourceB);

  ResearchContradiction resolution(String? resolution);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ResearchContradiction(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ResearchContradiction(...).copyWith(id: 12, name: "My name")
  /// ````
  ResearchContradiction call({
    String topic,
    String claimA,
    String sourceA,
    String claimB,
    String sourceB,
    String? resolution,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfResearchContradiction.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfResearchContradiction.copyWith.fieldName(...)`
class _$ResearchContradictionCWProxyImpl
    implements _$ResearchContradictionCWProxy {
  const _$ResearchContradictionCWProxyImpl(this._value);

  final ResearchContradiction _value;

  @override
  ResearchContradiction topic(String topic) => this(topic: topic);

  @override
  ResearchContradiction claimA(String claimA) => this(claimA: claimA);

  @override
  ResearchContradiction sourceA(String sourceA) => this(sourceA: sourceA);

  @override
  ResearchContradiction claimB(String claimB) => this(claimB: claimB);

  @override
  ResearchContradiction sourceB(String sourceB) => this(sourceB: sourceB);

  @override
  ResearchContradiction resolution(String? resolution) =>
      this(resolution: resolution);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ResearchContradiction(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ResearchContradiction(...).copyWith(id: 12, name: "My name")
  /// ````
  ResearchContradiction call({
    Object? topic = const $CopyWithPlaceholder(),
    Object? claimA = const $CopyWithPlaceholder(),
    Object? sourceA = const $CopyWithPlaceholder(),
    Object? claimB = const $CopyWithPlaceholder(),
    Object? sourceB = const $CopyWithPlaceholder(),
    Object? resolution = const $CopyWithPlaceholder(),
  }) {
    return ResearchContradiction(
      topic: topic == const $CopyWithPlaceholder()
          ? _value.topic
          // ignore: cast_nullable_to_non_nullable
          : topic as String,
      claimA: claimA == const $CopyWithPlaceholder()
          ? _value.claimA
          // ignore: cast_nullable_to_non_nullable
          : claimA as String,
      sourceA: sourceA == const $CopyWithPlaceholder()
          ? _value.sourceA
          // ignore: cast_nullable_to_non_nullable
          : sourceA as String,
      claimB: claimB == const $CopyWithPlaceholder()
          ? _value.claimB
          // ignore: cast_nullable_to_non_nullable
          : claimB as String,
      sourceB: sourceB == const $CopyWithPlaceholder()
          ? _value.sourceB
          // ignore: cast_nullable_to_non_nullable
          : sourceB as String,
      resolution: resolution == const $CopyWithPlaceholder()
          ? _value.resolution
          // ignore: cast_nullable_to_non_nullable
          : resolution as String?,
    );
  }
}

extension $ResearchContradictionCopyWith on ResearchContradiction {
  /// Returns a callable class that can be used as follows: `instanceOfResearchContradiction.copyWith(...)` or like so:`instanceOfResearchContradiction.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ResearchContradictionCWProxy get copyWith =>
      _$ResearchContradictionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ResearchContradiction _$ResearchContradictionFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ResearchContradiction',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'topic',
        'claim_a',
        'source_a',
        'claim_b',
        'source_b',
      ],
    );
    final val = ResearchContradiction(
      topic: $checkedConvert('topic', (v) => v as String),
      claimA: $checkedConvert('claim_a', (v) => v as String),
      sourceA: $checkedConvert('source_a', (v) => v as String),
      claimB: $checkedConvert('claim_b', (v) => v as String),
      sourceB: $checkedConvert('source_b', (v) => v as String),
      resolution: $checkedConvert('resolution', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'claimA': 'claim_a',
    'sourceA': 'source_a',
    'claimB': 'claim_b',
    'sourceB': 'source_b',
  },
);

Map<String, dynamic> _$ResearchContradictionToJson(
  ResearchContradiction instance,
) => <String, dynamic>{
  'topic': instance.topic,
  'claim_a': instance.claimA,
  'source_a': instance.sourceA,
  'claim_b': instance.claimB,
  'source_b': instance.sourceB,
  'resolution': ?instance.resolution,
};
