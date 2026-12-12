// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_cloud_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicCloudStatusCWProxy {
  PublicCloudStatus status(PublicCloudOverallStatus status);

  PublicCloudStatus allUp(bool allUp);

  PublicCloudStatus allVersionMatch(bool allVersionMatch);

  PublicCloudStatus version(String version);

  PublicCloudStatus baseVersion(String baseVersion);

  PublicCloudStatus build(String build);

  PublicCloudStatus shortHash(String shortHash);

  PublicCloudStatus builtAt(String builtAt);

  PublicCloudStatus probedSummary(PublicProbedSummary probedSummary);

  PublicCloudStatus corpus(PublicCorpusInfo corpus);

  PublicCloudStatus services(List<PublicServiceStatus> services);

  PublicCloudStatus connectedAgentsSummary(
    PublicConnectedAgentsSummary connectedAgentsSummary,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicCloudStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicCloudStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicCloudStatus call({
    PublicCloudOverallStatus status,
    bool allUp,
    bool allVersionMatch,
    String version,
    String baseVersion,
    String build,
    String shortHash,
    String builtAt,
    PublicProbedSummary probedSummary,
    PublicCorpusInfo corpus,
    List<PublicServiceStatus> services,
    PublicConnectedAgentsSummary connectedAgentsSummary,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicCloudStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicCloudStatus.copyWith.fieldName(...)`
class _$PublicCloudStatusCWProxyImpl implements _$PublicCloudStatusCWProxy {
  const _$PublicCloudStatusCWProxyImpl(this._value);

  final PublicCloudStatus _value;

  @override
  PublicCloudStatus status(PublicCloudOverallStatus status) =>
      this(status: status);

  @override
  PublicCloudStatus allUp(bool allUp) => this(allUp: allUp);

  @override
  PublicCloudStatus allVersionMatch(bool allVersionMatch) =>
      this(allVersionMatch: allVersionMatch);

  @override
  PublicCloudStatus version(String version) => this(version: version);

  @override
  PublicCloudStatus baseVersion(String baseVersion) =>
      this(baseVersion: baseVersion);

  @override
  PublicCloudStatus build(String build) => this(build: build);

  @override
  PublicCloudStatus shortHash(String shortHash) => this(shortHash: shortHash);

  @override
  PublicCloudStatus builtAt(String builtAt) => this(builtAt: builtAt);

  @override
  PublicCloudStatus probedSummary(PublicProbedSummary probedSummary) =>
      this(probedSummary: probedSummary);

  @override
  PublicCloudStatus corpus(PublicCorpusInfo corpus) => this(corpus: corpus);

  @override
  PublicCloudStatus services(List<PublicServiceStatus> services) =>
      this(services: services);

  @override
  PublicCloudStatus connectedAgentsSummary(
    PublicConnectedAgentsSummary connectedAgentsSummary,
  ) => this(connectedAgentsSummary: connectedAgentsSummary);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicCloudStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicCloudStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicCloudStatus call({
    Object? status = const $CopyWithPlaceholder(),
    Object? allUp = const $CopyWithPlaceholder(),
    Object? allVersionMatch = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? baseVersion = const $CopyWithPlaceholder(),
    Object? build = const $CopyWithPlaceholder(),
    Object? shortHash = const $CopyWithPlaceholder(),
    Object? builtAt = const $CopyWithPlaceholder(),
    Object? probedSummary = const $CopyWithPlaceholder(),
    Object? corpus = const $CopyWithPlaceholder(),
    Object? services = const $CopyWithPlaceholder(),
    Object? connectedAgentsSummary = const $CopyWithPlaceholder(),
  }) {
    return PublicCloudStatus(
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PublicCloudOverallStatus,
      allUp: allUp == const $CopyWithPlaceholder()
          ? _value.allUp
          // ignore: cast_nullable_to_non_nullable
          : allUp as bool,
      allVersionMatch: allVersionMatch == const $CopyWithPlaceholder()
          ? _value.allVersionMatch
          // ignore: cast_nullable_to_non_nullable
          : allVersionMatch as bool,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String,
      baseVersion: baseVersion == const $CopyWithPlaceholder()
          ? _value.baseVersion
          // ignore: cast_nullable_to_non_nullable
          : baseVersion as String,
      build: build == const $CopyWithPlaceholder()
          ? _value.build
          // ignore: cast_nullable_to_non_nullable
          : build as String,
      shortHash: shortHash == const $CopyWithPlaceholder()
          ? _value.shortHash
          // ignore: cast_nullable_to_non_nullable
          : shortHash as String,
      builtAt: builtAt == const $CopyWithPlaceholder()
          ? _value.builtAt
          // ignore: cast_nullable_to_non_nullable
          : builtAt as String,
      probedSummary: probedSummary == const $CopyWithPlaceholder()
          ? _value.probedSummary
          // ignore: cast_nullable_to_non_nullable
          : probedSummary as PublicProbedSummary,
      corpus: corpus == const $CopyWithPlaceholder()
          ? _value.corpus
          // ignore: cast_nullable_to_non_nullable
          : corpus as PublicCorpusInfo,
      services: services == const $CopyWithPlaceholder()
          ? _value.services
          // ignore: cast_nullable_to_non_nullable
          : services as List<PublicServiceStatus>,
      connectedAgentsSummary:
          connectedAgentsSummary == const $CopyWithPlaceholder()
          ? _value.connectedAgentsSummary
          // ignore: cast_nullable_to_non_nullable
          : connectedAgentsSummary as PublicConnectedAgentsSummary,
    );
  }
}

extension $PublicCloudStatusCopyWith on PublicCloudStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPublicCloudStatus.copyWith(...)` or like so:`instanceOfPublicCloudStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicCloudStatusCWProxy get copyWith =>
      _$PublicCloudStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicCloudStatus _$PublicCloudStatusFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PublicCloudStatus', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const [
          'status',
          'allUp',
          'allVersionMatch',
          'version',
          'baseVersion',
          'build',
          'shortHash',
          'builtAt',
          'probedSummary',
          'corpus',
          'services',
          'connectedAgentsSummary',
        ],
      );
      final val = PublicCloudStatus(
        status: $checkedConvert(
          'status',
          (v) => $enumDecode(_$PublicCloudOverallStatusEnumMap, v),
        ),
        allUp: $checkedConvert('allUp', (v) => v as bool),
        allVersionMatch: $checkedConvert('allVersionMatch', (v) => v as bool),
        version: $checkedConvert('version', (v) => v as String),
        baseVersion: $checkedConvert('baseVersion', (v) => v as String),
        build: $checkedConvert('build', (v) => v as String),
        shortHash: $checkedConvert('shortHash', (v) => v as String),
        builtAt: $checkedConvert('builtAt', (v) => v as String),
        probedSummary: $checkedConvert(
          'probedSummary',
          (v) => PublicProbedSummary.fromJson(v as Map<String, dynamic>),
        ),
        corpus: $checkedConvert(
          'corpus',
          (v) => PublicCorpusInfo.fromJson(v as Map<String, dynamic>),
        ),
        services: $checkedConvert(
          'services',
          (v) => (v as List<dynamic>)
              .map(
                (e) => PublicServiceStatus.fromJson(e as Map<String, dynamic>),
              )
              .toList(),
        ),
        connectedAgentsSummary: $checkedConvert(
          'connectedAgentsSummary',
          (v) =>
              PublicConnectedAgentsSummary.fromJson(v as Map<String, dynamic>),
        ),
      );
      return val;
    });

Map<String, dynamic> _$PublicCloudStatusToJson(PublicCloudStatus instance) =>
    <String, dynamic>{
      'status': _$PublicCloudOverallStatusEnumMap[instance.status]!,
      'allUp': instance.allUp,
      'allVersionMatch': instance.allVersionMatch,
      'version': instance.version,
      'baseVersion': instance.baseVersion,
      'build': instance.build,
      'shortHash': instance.shortHash,
      'builtAt': instance.builtAt,
      'probedSummary': instance.probedSummary.toJson(),
      'corpus': instance.corpus.toJson(),
      'services': instance.services.map((e) => e.toJson()).toList(),
      'connectedAgentsSummary': instance.connectedAgentsSummary.toJson(),
    };

const _$PublicCloudOverallStatusEnumMap = {
  PublicCloudOverallStatus.operational: 'operational',
  PublicCloudOverallStatus.degraded: 'degraded',
  PublicCloudOverallStatus.outage: 'outage',
};
