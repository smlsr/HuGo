// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'pipeline_prompt_release_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PipelinePromptReleaseListResponseCWProxy {
  PipelinePromptReleaseListResponse latest(PipelinePromptRelease latest);

  PipelinePromptReleaseListResponse versions(
    List<PipelinePromptRelease> versions,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelinePromptReleaseListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelinePromptReleaseListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelinePromptReleaseListResponse call({
    PipelinePromptRelease latest,
    List<PipelinePromptRelease> versions,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPipelinePromptReleaseListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPipelinePromptReleaseListResponse.copyWith.fieldName(...)`
class _$PipelinePromptReleaseListResponseCWProxyImpl
    implements _$PipelinePromptReleaseListResponseCWProxy {
  const _$PipelinePromptReleaseListResponseCWProxyImpl(this._value);

  final PipelinePromptReleaseListResponse _value;

  @override
  PipelinePromptReleaseListResponse latest(PipelinePromptRelease latest) =>
      this(latest: latest);

  @override
  PipelinePromptReleaseListResponse versions(
    List<PipelinePromptRelease> versions,
  ) => this(versions: versions);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PipelinePromptReleaseListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PipelinePromptReleaseListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  PipelinePromptReleaseListResponse call({
    Object? latest = const $CopyWithPlaceholder(),
    Object? versions = const $CopyWithPlaceholder(),
  }) {
    return PipelinePromptReleaseListResponse(
      latest: latest == const $CopyWithPlaceholder()
          ? _value.latest
          // ignore: cast_nullable_to_non_nullable
          : latest as PipelinePromptRelease,
      versions: versions == const $CopyWithPlaceholder()
          ? _value.versions
          // ignore: cast_nullable_to_non_nullable
          : versions as List<PipelinePromptRelease>,
    );
  }
}

extension $PipelinePromptReleaseListResponseCopyWith
    on PipelinePromptReleaseListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfPipelinePromptReleaseListResponse.copyWith(...)` or like so:`instanceOfPipelinePromptReleaseListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PipelinePromptReleaseListResponseCWProxy get copyWith =>
      _$PipelinePromptReleaseListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PipelinePromptReleaseListResponse _$PipelinePromptReleaseListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PipelinePromptReleaseListResponse', json, (
  $checkedConvert,
) {
  $checkKeys(json, requiredKeys: const ['latest', 'versions']);
  final val = PipelinePromptReleaseListResponse(
    latest: $checkedConvert(
      'latest',
      (v) => PipelinePromptRelease.fromJson(v as Map<String, dynamic>),
    ),
    versions: $checkedConvert(
      'versions',
      (v) => (v as List<dynamic>)
          .map((e) => PipelinePromptRelease.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PipelinePromptReleaseListResponseToJson(
  PipelinePromptReleaseListResponse instance,
) => <String, dynamic>{
  'latest': instance.latest.toJson(),
  'versions': instance.versions.map((e) => e.toJson()).toList(),
};
