// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_research_bundle_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateResearchBundleRequestCWProxy {
  CreateResearchBundleRequest botId(String botId);

  CreateResearchBundleRequest title(String title);

  CreateResearchBundleRequest query(String query);

  CreateResearchBundleRequest conversationId(String? conversationId);

  CreateResearchBundleRequest runId(String? runId);

  CreateResearchBundleRequest deviceId(String? deviceId);

  CreateResearchBundleRequest subQuestions(List<String>? subQuestions);

  CreateResearchBundleRequest artifactFormat(
    ResearchArtifactFormat? artifactFormat,
  );

  CreateResearchBundleRequest storageTier(StorageTier? storageTier);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateResearchBundleRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateResearchBundleRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateResearchBundleRequest call({
    String botId,
    String title,
    String query,
    String? conversationId,
    String? runId,
    String? deviceId,
    List<String>? subQuestions,
    ResearchArtifactFormat? artifactFormat,
    StorageTier? storageTier,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateResearchBundleRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateResearchBundleRequest.copyWith.fieldName(...)`
class _$CreateResearchBundleRequestCWProxyImpl
    implements _$CreateResearchBundleRequestCWProxy {
  const _$CreateResearchBundleRequestCWProxyImpl(this._value);

  final CreateResearchBundleRequest _value;

  @override
  CreateResearchBundleRequest botId(String botId) => this(botId: botId);

  @override
  CreateResearchBundleRequest title(String title) => this(title: title);

  @override
  CreateResearchBundleRequest query(String query) => this(query: query);

  @override
  CreateResearchBundleRequest conversationId(String? conversationId) =>
      this(conversationId: conversationId);

  @override
  CreateResearchBundleRequest runId(String? runId) => this(runId: runId);

  @override
  CreateResearchBundleRequest deviceId(String? deviceId) =>
      this(deviceId: deviceId);

  @override
  CreateResearchBundleRequest subQuestions(List<String>? subQuestions) =>
      this(subQuestions: subQuestions);

  @override
  CreateResearchBundleRequest artifactFormat(
    ResearchArtifactFormat? artifactFormat,
  ) => this(artifactFormat: artifactFormat);

  @override
  CreateResearchBundleRequest storageTier(StorageTier? storageTier) =>
      this(storageTier: storageTier);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateResearchBundleRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateResearchBundleRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateResearchBundleRequest call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? query = const $CopyWithPlaceholder(),
    Object? conversationId = const $CopyWithPlaceholder(),
    Object? runId = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? subQuestions = const $CopyWithPlaceholder(),
    Object? artifactFormat = const $CopyWithPlaceholder(),
    Object? storageTier = const $CopyWithPlaceholder(),
  }) {
    return CreateResearchBundleRequest(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      query: query == const $CopyWithPlaceholder()
          ? _value.query
          // ignore: cast_nullable_to_non_nullable
          : query as String,
      conversationId: conversationId == const $CopyWithPlaceholder()
          ? _value.conversationId
          // ignore: cast_nullable_to_non_nullable
          : conversationId as String?,
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      subQuestions: subQuestions == const $CopyWithPlaceholder()
          ? _value.subQuestions
          // ignore: cast_nullable_to_non_nullable
          : subQuestions as List<String>?,
      artifactFormat: artifactFormat == const $CopyWithPlaceholder()
          ? _value.artifactFormat
          // ignore: cast_nullable_to_non_nullable
          : artifactFormat as ResearchArtifactFormat?,
      storageTier: storageTier == const $CopyWithPlaceholder()
          ? _value.storageTier
          // ignore: cast_nullable_to_non_nullable
          : storageTier as StorageTier?,
    );
  }
}

extension $CreateResearchBundleRequestCopyWith on CreateResearchBundleRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateResearchBundleRequest.copyWith(...)` or like so:`instanceOfCreateResearchBundleRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateResearchBundleRequestCWProxy get copyWith =>
      _$CreateResearchBundleRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateResearchBundleRequest _$CreateResearchBundleRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateResearchBundleRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['bot_id', 'title', 'query']);
    final val = CreateResearchBundleRequest(
      botId: $checkedConvert('bot_id', (v) => v as String),
      title: $checkedConvert('title', (v) => v as String),
      query: $checkedConvert('query', (v) => v as String),
      conversationId: $checkedConvert('conversation_id', (v) => v as String?),
      runId: $checkedConvert('run_id', (v) => v as String?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
      subQuestions: $checkedConvert(
        'sub_questions',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      artifactFormat: $checkedConvert(
        'artifact_format',
        (v) => $enumDecodeNullable(_$ResearchArtifactFormatEnumMap, v),
      ),
      storageTier: $checkedConvert(
        'storage_tier',
        (v) => $enumDecodeNullable(_$StorageTierEnumMap, v),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'conversationId': 'conversation_id',
    'runId': 'run_id',
    'deviceId': 'device_id',
    'subQuestions': 'sub_questions',
    'artifactFormat': 'artifact_format',
    'storageTier': 'storage_tier',
  },
);

Map<String, dynamic> _$CreateResearchBundleRequestToJson(
  CreateResearchBundleRequest instance,
) => <String, dynamic>{
  'bot_id': instance.botId,
  'title': instance.title,
  'query': instance.query,
  'conversation_id': ?instance.conversationId,
  'run_id': ?instance.runId,
  'device_id': ?instance.deviceId,
  'sub_questions': ?instance.subQuestions,
  'artifact_format': ?_$ResearchArtifactFormatEnumMap[instance.artifactFormat],
  'storage_tier': ?_$StorageTierEnumMap[instance.storageTier],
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
