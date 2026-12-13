// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'research_bundle.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ResearchBundleCWProxy {
  ResearchBundle id(String id);

  ResearchBundle botId(String botId);

  ResearchBundle conversationId(String? conversationId);

  ResearchBundle runId(String? runId);

  ResearchBundle title(String title);

  ResearchBundle query(String query);

  ResearchBundle status(ResearchStatus status);

  ResearchBundle subQuestions(List<String> subQuestions);

  ResearchBundle contradictions(List<ResearchContradiction> contradictions);

  ResearchBundle artifactBlobSha(String? artifactBlobSha);

  ResearchBundle artifactFormat(ResearchArtifactFormat artifactFormat);

  ResearchBundle storageTier(StorageTier storageTier);

  ResearchBundle sourceCount(int? sourceCount);

  ResearchBundle noteCount(int? noteCount);

  ResearchBundle createdAt(DateTime createdAt);

  ResearchBundle updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ResearchBundle(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ResearchBundle(...).copyWith(id: 12, name: "My name")
  /// ````
  ResearchBundle call({
    String id,
    String botId,
    String? conversationId,
    String? runId,
    String title,
    String query,
    ResearchStatus status,
    List<String> subQuestions,
    List<ResearchContradiction> contradictions,
    String? artifactBlobSha,
    ResearchArtifactFormat artifactFormat,
    StorageTier storageTier,
    int? sourceCount,
    int? noteCount,
    DateTime createdAt,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfResearchBundle.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfResearchBundle.copyWith.fieldName(...)`
class _$ResearchBundleCWProxyImpl implements _$ResearchBundleCWProxy {
  const _$ResearchBundleCWProxyImpl(this._value);

  final ResearchBundle _value;

  @override
  ResearchBundle id(String id) => this(id: id);

  @override
  ResearchBundle botId(String botId) => this(botId: botId);

  @override
  ResearchBundle conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  ResearchBundle runId(String? runId) => this(runId: runId);

  @override
  ResearchBundle title(String title) => this(title: title);

  @override
  ResearchBundle query(String query) => this(query: query);

  @override
  ResearchBundle status(ResearchStatus status) => this(status: status);

  @override
  ResearchBundle subQuestions(List<String> subQuestions) =>
      this(subQuestions: subQuestions);

  @override
  ResearchBundle contradictions(List<ResearchContradiction> contradictions) =>
      this(contradictions: contradictions);

  @override
  ResearchBundle artifactBlobSha(String? artifactBlobSha) =>
      this(artifactBlobSha: artifactBlobSha);

  @override
  ResearchBundle artifactFormat(ResearchArtifactFormat artifactFormat) =>
      this(artifactFormat: artifactFormat);

  @override
  ResearchBundle storageTier(StorageTier storageTier) =>
      this(storageTier: storageTier);

  @override
  ResearchBundle sourceCount(int? sourceCount) =>
      this(sourceCount: sourceCount);

  @override
  ResearchBundle noteCount(int? noteCount) => this(noteCount: noteCount);

  @override
  ResearchBundle createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  ResearchBundle updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ResearchBundle(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ResearchBundle(...).copyWith(id: 12, name: "My name")
  /// ````
  ResearchBundle call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? query = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? subQuestions = const $CopyWithPlaceholder(),
    Object? contradictions = const $CopyWithPlaceholder(),
    Object? artifactBlobSha = const $CopyWithPlaceholder(),
    Object? artifactFormat = const $CopyWithPlaceholder(),
    Object? storageTier = const $CopyWithPlaceholder(),
    Object? sourceCount = const $CopyWithPlaceholder(),
    Object? noteCount = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return ResearchBundle(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      query: query == const $CopyWithPlaceholder()
          ? _value.query
          // ignore: cast_nullable_to_non_nullable
          : query as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as ResearchStatus,
      subQuestions: subQuestions == const $CopyWithPlaceholder()
          ? _value.subQuestions
          // ignore: cast_nullable_to_non_nullable
          : subQuestions as List<String>,
      contradictions: contradictions == const $CopyWithPlaceholder()
          ? _value.contradictions
          // ignore: cast_nullable_to_non_nullable
          : contradictions as List<ResearchContradiction>,
      artifactBlobSha: artifactBlobSha == const $CopyWithPlaceholder()
          ? _value.artifactBlobSha
          // ignore: cast_nullable_to_non_nullable
          : artifactBlobSha as String?,
      artifactFormat: artifactFormat == const $CopyWithPlaceholder()
          ? _value.artifactFormat
          // ignore: cast_nullable_to_non_nullable
          : artifactFormat as ResearchArtifactFormat,
      storageTier: storageTier == const $CopyWithPlaceholder()
          ? _value.storageTier
          // ignore: cast_nullable_to_non_nullable
          : storageTier as StorageTier,
      sourceCount: sourceCount == const $CopyWithPlaceholder()
          ? _value.sourceCount
          // ignore: cast_nullable_to_non_nullable
          : sourceCount as int?,
      noteCount: noteCount == const $CopyWithPlaceholder()
          ? _value.noteCount
          // ignore: cast_nullable_to_non_nullable
          : noteCount as int?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $ResearchBundleCopyWith on ResearchBundle {
  /// Returns a callable class that can be used as follows: `instanceOfResearchBundle.copyWith(...)` or like so:`instanceOfResearchBundle.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ResearchBundleCWProxy get copyWith => _$ResearchBundleCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ResearchBundle _$ResearchBundleFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ResearchBundle',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'bot_id',
        'title',
        'query',
        'status',
        'sub_questions',
        'contradictions',
        'artifact_format',
        'storage_tier',
        'created_at',
        'updated_at',
      ],
    );
    final val = ResearchBundle(
      id: $checkedConvert('id', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      title: $checkedConvert('title', (v) => v as String),
      query: $checkedConvert('query', (v) => v as String),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$ResearchStatusEnumMap, v),
      ),
      subQuestions: $checkedConvert(
        'sub_questions',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      contradictions: $checkedConvert(
        'contradictions',
        (v) => (v as List<dynamic>)
            .map(
              (e) => ResearchContradiction.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      artifactBlobSha: $checkedConvert(
        'artifact_blob_sha',
        (v) => v as String?,
      ),
      artifactFormat: $checkedConvert(
        'artifact_format',
        (v) => $enumDecode(_$ResearchArtifactFormatEnumMap, v),
      ),
      storageTier: $checkedConvert(
        'storage_tier',
        (v) => $enumDecode(_$StorageTierEnumMap, v),
      ),
      sourceCount: $checkedConvert('source_count', (v) => (v as num?)?.toInt()),
      noteCount: $checkedConvert('note_count', (v) => (v as num?)?.toInt()),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
    'runId': 'run_id',
    'subQuestions': 'sub_questions',
    'artifactBlobSha': 'artifact_blob_sha',
    'artifactFormat': 'artifact_format',
    'storageTier': 'storage_tier',
    'sourceCount': 'source_count',
    'noteCount': 'note_count',
    'createdAt': 'created_at',
    'updatedAt': 'updated_at',
  },
);

Map<String, dynamic> _$ResearchBundleToJson(
  ResearchBundle instance,
) => <String, dynamic>{
  'id': instance.id,
  'bot_id': instance.botId,
  'conversation_id': ?instance.conversationId,
  'run_id': ?instance.runId,
  'title': instance.title,
  'query': instance.query,
  'status': _$ResearchStatusEnumMap[instance.status]!,
  'sub_questions': instance.subQuestions,
  'contradictions': instance.contradictions.map((e) => e.toJson()).toList(),
  'artifact_blob_sha': ?instance.artifactBlobSha,
  'artifact_format': _$ResearchArtifactFormatEnumMap[instance.artifactFormat]!,
  'storage_tier': _$StorageTierEnumMap[instance.storageTier]!,
  'source_count': ?instance.sourceCount,
  'note_count': ?instance.noteCount,
  'created_at': instance.createdAt.toIso8601String(),
  'updated_at': instance.updatedAt.toIso8601String(),
};

const _$ResearchStatusEnumMap = {
  ResearchStatus.decomposing: 'decomposing',
  ResearchStatus.gathering: 'gathering',
  ResearchStatus.synthesizing: 'synthesizing',
  ResearchStatus.done: 'done',
  ResearchStatus.failed: 'failed',
};

const _$ResearchArtifactFormatEnumMap = {
  ResearchArtifactFormat.md: 'md',
  ResearchArtifactFormat.html: 'html',
  ResearchArtifactFormat.pdf: 'pdf',
};

const _$StorageTierEnumMap = {
  StorageTier.cloud: 'cloud',
  StorageTier.host: 'host',
  StorageTier.localCache: 'local_cache',
};
