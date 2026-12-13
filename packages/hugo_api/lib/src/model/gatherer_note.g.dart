// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'gatherer_note.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$GathererNoteCWProxy {
  GathererNote id(String id);

  GathererNote bundleId(String bundleId);

  GathererNote sourceId(String? sourceId);

  GathererNote subQuestionIdx(int subQuestionIdx);

  GathererNote claim(String claim);

  GathererNote excerpt(String excerpt);

  GathererNote confidence(ResearchNoteConfidence confidence);

  GathererNote createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `GathererNote(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// GathererNote(...).copyWith(id: 12, name: "My name")
  /// ````
  GathererNote call({
    String id,
    String bundleId,
    String? sourceId,
    int subQuestionIdx,
    String claim,
    String excerpt,
    ResearchNoteConfidence confidence,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfGathererNote.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfGathererNote.copyWith.fieldName(...)`
class _$GathererNoteCWProxyImpl implements _$GathererNoteCWProxy {
  const _$GathererNoteCWProxyImpl(this._value);

  final GathererNote _value;

  @override
  GathererNote id(String id) => this(id: id);

  @override
  GathererNote bundleId(String bundleId) => this(bundleId: bundleId);

  @override
  GathererNote sourceId(String? sourceId) => this(sourceId: sourceId);

  @override
  GathererNote subQuestionIdx(int subQuestionIdx) =>
      this(subQuestionIdx: subQuestionIdx);

  @override
  GathererNote claim(String claim) => this(claim: claim);

  @override
  GathererNote excerpt(String excerpt) => this(excerpt: excerpt);

  @override
  GathererNote confidence(ResearchNoteConfidence confidence) =>
      this(confidence: confidence);

  @override
  GathererNote createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `GathererNote(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// GathererNote(...).copyWith(id: 12, name: "My name")
  /// ````
  GathererNote call({
    Object? id = const $CopyWithPlaceholder(),
    Object? bundleId = const $CopyWithPlaceholder(),
    Object? sourceId = const $CopyWithPlaceholder(),
    Object? subQuestionIdx = const $CopyWithPlaceholder(),
    Object? claim = const $CopyWithPlaceholder(),
    Object? excerpt = const $CopyWithPlaceholder(),
    Object? confidence = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return GathererNote(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      bundleId: bundleId == const $CopyWithPlaceholder()
          ? _value.bundleId
          // ignore: cast_nullable_to_non_nullable
          : bundleId as String,
      sourceId: sourceId == const $CopyWithPlaceholder()
          ? _value.sourceId
          // ignore: cast_nullable_to_non_nullable
          : sourceId as String?,
      subQuestionIdx: subQuestionIdx == const $CopyWithPlaceholder()
          ? _value.subQuestionIdx
          // ignore: cast_nullable_to_non_nullable
          : subQuestionIdx as int,
      claim: claim == const $CopyWithPlaceholder()
          ? _value.claim
          // ignore: cast_nullable_to_non_nullable
          : claim as String,
      excerpt: excerpt == const $CopyWithPlaceholder()
          ? _value.excerpt
          // ignore: cast_nullable_to_non_nullable
          : excerpt as String,
      confidence: confidence == const $CopyWithPlaceholder()
          ? _value.confidence
          // ignore: cast_nullable_to_non_nullable
          : confidence as ResearchNoteConfidence,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $GathererNoteCopyWith on GathererNote {
  /// Returns a callable class that can be used as follows: `instanceOfGathererNote.copyWith(...)` or like so:`instanceOfGathererNote.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$GathererNoteCWProxy get copyWith => _$GathererNoteCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

GathererNote _$GathererNoteFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'GathererNote',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'bundle_id',
            'sub_question_idx',
            'claim',
            'excerpt',
            'confidence',
            'created_at',
          ],
        );
        final val = GathererNote(
          id: $checkedConvert('id', (v) => v as String),
          bundleId: $checkedConvert('bundle_id', (v) => v as String),
          sourceId: $checkedConvert('source_id', (v) => v as String?),
          subQuestionIdx: $checkedConvert(
            'sub_question_idx',
            (v) => (v as num).toInt(),
          ),
          claim: $checkedConvert('claim', (v) => v as String),
          excerpt: $checkedConvert('excerpt', (v) => v as String),
          confidence: $checkedConvert(
            'confidence',
            (v) => $enumDecode(_$ResearchNoteConfidenceEnumMap, v),
          ),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'bundleId': 'bundle_id',
        'sourceId': 'source_id',
        'subQuestionIdx': 'sub_question_idx',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$GathererNoteToJson(GathererNote instance) =>
    <String, dynamic>{
      'id': instance.id,
      'bundle_id': instance.bundleId,
      'source_id': ?instance.sourceId,
      'sub_question_idx': instance.subQuestionIdx,
      'claim': instance.claim,
      'excerpt': instance.excerpt,
      'confidence': _$ResearchNoteConfidenceEnumMap[instance.confidence]!,
      'created_at': instance.createdAt.toIso8601String(),
    };

const _$ResearchNoteConfidenceEnumMap = {
  ResearchNoteConfidence.high: 'high',
  ResearchNoteConfidence.medium: 'medium',
  ResearchNoteConfidence.low: 'low',
};
