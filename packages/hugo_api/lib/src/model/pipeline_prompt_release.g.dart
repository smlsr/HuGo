// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'pipeline_prompt_release.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PipelinePromptReleaseCWProxy {
  PipelinePromptRelease version(int version);

  PipelinePromptRelease sha256(String sha256);

  PipelinePromptRelease pipelineConfig(PipelineConfig pipelineConfig);

  PipelinePromptRelease stages(List<PipelinePromptStage> stages);

  PipelinePromptRelease releaseNotes(String releaseNotes);

  PipelinePromptRelease publishedBy(String publishedBy);

  PipelinePromptRelease publishedByEmail(String? publishedByEmail);

  PipelinePromptRelease publishedByName(String? publishedByName);

  PipelinePromptRelease restoredFromVersion(int? restoredFromVersion);

  PipelinePromptRelease publishedAt(DateTime publishedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelinePromptRelease(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelinePromptRelease(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelinePromptRelease call({
    int version,
    String sha256,
    PipelineConfig pipelineConfig,
    List<PipelinePromptStage> stages,
    String releaseNotes,
    String publishedBy,
    String? publishedByEmail,
    String? publishedByName,
    int? restoredFromVersion,
    DateTime publishedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPipelinePromptRelease.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPipelinePromptRelease.copyWith.fieldName(...)`
class _$PipelinePromptReleaseCWProxyImpl
    implements _$PipelinePromptReleaseCWProxy {
  const _$PipelinePromptReleaseCWProxyImpl(this._value);

  final PipelinePromptRelease _value;

  @override
  PipelinePromptRelease version(int version) => this(version: version);

  @override
  PipelinePromptRelease sha256(String sha256) => this(sha256: sha256);

  @override
  PipelinePromptRelease pipelineConfig(PipelineConfig pipelineConfig) =>
      this(pipelineConfig: pipelineConfig);

  @override
  PipelinePromptRelease stages(List<PipelinePromptStage> stages) =>
      this(stages: stages);

  @override
  PipelinePromptRelease releaseNotes(String releaseNotes) =>
      this(releaseNotes: releaseNotes);

  @override
  PipelinePromptRelease publishedBy(String publishedBy) =>
      this(publishedBy: publishedBy);

  @override
  PipelinePromptRelease publishedByEmail(String? publishedByEmail) =>
      this(publishedByEmail: publishedByEmail);

  @override
  PipelinePromptRelease publishedByName(String? publishedByName) =>
      this(publishedByName: publishedByName);

  @override
  PipelinePromptRelease restoredFromVersion(int? restoredFromVersion) =>
      this(restoredFromVersion: restoredFromVersion);

  @override
  PipelinePromptRelease publishedAt(DateTime publishedAt) =>
      this(publishedAt: publishedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelinePromptRelease(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelinePromptRelease(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelinePromptRelease call({
    Object? version = const $CopyWithPlaceholder(),
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? pipelineConfig = const $CopyWithPlaceholder(),
    Object? stages = const $CopyWithPlaceholder(),
    Object? releaseNotes = const $CopyWithPlaceholder(),
    Object? publishedBy = const $CopyWithPlaceholder(),
    Object? publishedByEmail = const $CopyWithPlaceholder(),
    Object? publishedByName = const $CopyWithPlaceholder(),
    Object? restoredFromVersion = const $CopyWithPlaceholder(),
    Object? publishedAt = const $CopyWithPlaceholder(),
  }) {
    return PipelinePromptRelease(
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String,
      pipelineConfig: pipelineConfig == const $CopyWithPlaceholder()
          ? _value.pipelineConfig
          // ignore: cast_nullable_to_non_nullable
          : pipelineConfig as PipelineConfig,
      stages: stages == const $CopyWithPlaceholder()
          ? _value.stages
          // ignore: cast_nullable_to_non_nullable
          : stages as List<PipelinePromptStage>,
      releaseNotes: releaseNotes == const $CopyWithPlaceholder()
          ? _value.releaseNotes
          // ignore: cast_nullable_to_non_nullable
          : releaseNotes as String,
      publishedBy: publishedBy == const $CopyWithPlaceholder()
          ? _value.publishedBy
          // ignore: cast_nullable_to_non_nullable
          : publishedBy as String,
      publishedByEmail: publishedByEmail == const $CopyWithPlaceholder()
          ? _value.publishedByEmail
          // ignore: cast_nullable_to_non_nullable
          : publishedByEmail as String?,
      publishedByName: publishedByName == const $CopyWithPlaceholder()
          ? _value.publishedByName
          // ignore: cast_nullable_to_non_nullable
          : publishedByName as String?,
      restoredFromVersion: restoredFromVersion == const $CopyWithPlaceholder()
          ? _value.restoredFromVersion
          // ignore: cast_nullable_to_non_nullable
          : restoredFromVersion as int?,
      publishedAt: publishedAt == const $CopyWithPlaceholder()
          ? _value.publishedAt
          // ignore: cast_nullable_to_non_nullable
          : publishedAt as DateTime,
    );
  }
}

extension $PipelinePromptReleaseCopyWith on PipelinePromptRelease {
  /// Returns a callable class that can be used as follows: `instanceOfPipelinePromptRelease.copyWith(...)` or like so:`instanceOfPipelinePromptRelease.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PipelinePromptReleaseCWProxy get copyWith =>
      _$PipelinePromptReleaseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PipelinePromptRelease _$PipelinePromptReleaseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PipelinePromptRelease',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'version',
        'sha256',
        'pipeline_config',
        'stages',
        'release_notes',
        'published_by',
        'published_at',
      ],
    );
    final val = PipelinePromptRelease(
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      sha256: $checkedConvert('sha256', (v) => v as String),
      pipelineConfig: $checkedConvert(
        'pipeline_config',
        (v) => PipelineConfig.fromJson(v as Map<String, dynamic>),
      ),
      stages: $checkedConvert(
        'stages',
        (v) => (v as List<dynamic>)
            .map((e) => PipelinePromptStage.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      releaseNotes: $checkedConvert('release_notes', (v) => v as String),
      publishedBy: $checkedConvert('published_by', (v) => v as String),
      publishedByEmail: $checkedConvert(
        'published_by_email',
        (v) => v as String?,
      ),
      publishedByName: $checkedConvert(
        'published_by_name',
        (v) => v as String?,
      ),
      restoredFromVersion: $checkedConvert(
        'restored_from_version',
        (v) => (v as num?)?.toInt(),
      ),
      publishedAt: $checkedConvert(
        'published_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'pipelineConfig': 'pipeline_config',
    'releaseNotes': 'release_notes',
    'publishedBy': 'published_by',
    'publishedByEmail': 'published_by_email',
    'publishedByName': 'published_by_name',
    'restoredFromVersion': 'restored_from_version',
    'publishedAt': 'published_at',
  },
);

Map<String, dynamic> _$PipelinePromptReleaseToJson(
  PipelinePromptRelease instance,
) => <String, dynamic>{
  'version': instance.version,
  'sha256': instance.sha256,
  'pipeline_config': instance.pipelineConfig.toJson(),
  'stages': instance.stages.map((e) => e.toJson()).toList(),
  'release_notes': instance.releaseNotes,
  'published_by': instance.publishedBy,
  'published_by_email': ?instance.publishedByEmail,
  'published_by_name': ?instance.publishedByName,
  'restored_from_version': ?instance.restoredFromVersion,
  'published_at': instance.publishedAt.toIso8601String(),
};
