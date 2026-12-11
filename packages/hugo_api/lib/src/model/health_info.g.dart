// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'health_info.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$HealthInfoCWProxy {
  HealthInfo status(String status);

  HealthInfo service(String service);

  HealthInfo version(String version);

  HealthInfo baseVersion(String baseVersion);

  HealthInfo build(String build);

  HealthInfo hash(String hash);

  HealthInfo shortHash(String shortHash);

  HealthInfo commit(String commit);

  HealthInfo buildDate(String buildDate);

  HealthInfo runtime(String runtime);

  HealthInfo os(String os);

  HealthInfo hostname(String hostname);

  HealthInfo startedAt(String startedAt);

  HealthInfo uptimeSec(String uptimeSec);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `HealthInfo(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// HealthInfo(...).copyWith(id: 12, name: "My name")
  /// ````
  HealthInfo call({
    String status,
    String service,
    String version,
    String baseVersion,
    String build,
    String hash,
    String shortHash,
    String commit,
    String buildDate,
    String runtime,
    String os,
    String hostname,
    String startedAt,
    String uptimeSec,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfHealthInfo.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfHealthInfo.copyWith.fieldName(...)`
class _$HealthInfoCWProxyImpl implements _$HealthInfoCWProxy {
  const _$HealthInfoCWProxyImpl(this._value);

  final HealthInfo _value;

  @override
  HealthInfo status(String status) => this(status: status);

  @override
  HealthInfo service(String service) => this(service: service);

  @override
  HealthInfo version(String version) => this(version: version);

  @override
  HealthInfo baseVersion(String baseVersion) => this(baseVersion: baseVersion);

  @override
  HealthInfo build(String build) => this(build: build);

  @override
  HealthInfo hash(String hash) => this(hash: hash);

  @override
  HealthInfo shortHash(String shortHash) => this(shortHash: shortHash);

  @override
  HealthInfo commit(String commit) => this(commit: commit);

  @override
  HealthInfo buildDate(String buildDate) => this(buildDate: buildDate);

  @override
  HealthInfo runtime(String runtime) => this(runtime: runtime);

  @override
  HealthInfo os(String os) => this(os: os);

  @override
  HealthInfo hostname(String hostname) => this(hostname: hostname);

  @override
  HealthInfo startedAt(String startedAt) => this(startedAt: startedAt);

  @override
  HealthInfo uptimeSec(String uptimeSec) => this(uptimeSec: uptimeSec);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `HealthInfo(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// HealthInfo(...).copyWith(id: 12, name: "My name")
  /// ````
  HealthInfo call({
    Object? status = const $CopyWithPlaceholder(),
    Object? service = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? baseVersion = const $CopyWithPlaceholder(),
    Object? build = const $CopyWithPlaceholder(),
    Object? hash = const $CopyWithPlaceholder(),
    Object? shortHash = const $CopyWithPlaceholder(),
    Object? commit = const $CopyWithPlaceholder(),
    Object? buildDate = const $CopyWithPlaceholder(),
    Object? runtime = const $CopyWithPlaceholder(),
    Object? os = const $CopyWithPlaceholder(),
    Object? hostname = const $CopyWithPlaceholder(),
    Object? startedAt = const $CopyWithPlaceholder(),
    Object? uptimeSec = const $CopyWithPlaceholder(),
  }) {
    return HealthInfo(
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String,
      service: service == const $CopyWithPlaceholder()
          ? _value.service
          // ignore: cast_nullable_to_non_nullable
          : service as String,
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
      hash: hash == const $CopyWithPlaceholder()
          ? _value.hash
          // ignore: cast_nullable_to_non_nullable
          : hash as String,
      shortHash: shortHash == const $CopyWithPlaceholder()
          ? _value.shortHash
          // ignore: cast_nullable_to_non_nullable
          : shortHash as String,
      commit: commit == const $CopyWithPlaceholder()
          ? _value.commit
          // ignore: cast_nullable_to_non_nullable
          : commit as String,
      buildDate: buildDate == const $CopyWithPlaceholder()
          ? _value.buildDate
          // ignore: cast_nullable_to_non_nullable
          : buildDate as String,
      runtime: runtime == const $CopyWithPlaceholder()
          ? _value.runtime
          // ignore: cast_nullable_to_non_nullable
          : runtime as String,
      os: os == const $CopyWithPlaceholder()
          ? _value.os
          // ignore: cast_nullable_to_non_nullable
          : os as String,
      hostname: hostname == const $CopyWithPlaceholder()
          ? _value.hostname
          // ignore: cast_nullable_to_non_nullable
          : hostname as String,
      startedAt: startedAt == const $CopyWithPlaceholder()
          ? _value.startedAt
          // ignore: cast_nullable_to_non_nullable
          : startedAt as String,
      uptimeSec: uptimeSec == const $CopyWithPlaceholder()
          ? _value.uptimeSec
          // ignore: cast_nullable_to_non_nullable
          : uptimeSec as String,
    );
  }
}

extension $HealthInfoCopyWith on HealthInfo {
  /// Returns a callable class that can be used as follows: `instanceOfHealthInfo.copyWith(...)` or like so:`instanceOfHealthInfo.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$HealthInfoCWProxy get copyWith => _$HealthInfoCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

HealthInfo _$HealthInfoFromJson(Map<String, dynamic> json) =>
    $checkedCreate('HealthInfo', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const [
          'status',
          'service',
          'version',
          'baseVersion',
          'build',
          'hash',
          'shortHash',
          'commit',
          'buildDate',
          'runtime',
          'os',
          'hostname',
          'startedAt',
          'uptimeSec',
        ],
      );
      final val = HealthInfo(
        status: $checkedConvert('status', (v) => v as String),
        service: $checkedConvert('service', (v) => v as String),
        version: $checkedConvert('version', (v) => v as String),
        baseVersion: $checkedConvert('baseVersion', (v) => v as String),
        build: $checkedConvert('build', (v) => v as String),
        hash: $checkedConvert('hash', (v) => v as String),
        shortHash: $checkedConvert('shortHash', (v) => v as String),
        commit: $checkedConvert('commit', (v) => v as String),
        buildDate: $checkedConvert('buildDate', (v) => v as String),
        runtime: $checkedConvert('runtime', (v) => v as String),
        os: $checkedConvert('os', (v) => v as String),
        hostname: $checkedConvert('hostname', (v) => v as String),
        startedAt: $checkedConvert('startedAt', (v) => v as String),
        uptimeSec: $checkedConvert('uptimeSec', (v) => v as String),
      );
      return val;
    });

Map<String, dynamic> _$HealthInfoToJson(HealthInfo instance) =>
    <String, dynamic>{
      'status': instance.status,
      'service': instance.service,
      'version': instance.version,
      'baseVersion': instance.baseVersion,
      'build': instance.build,
      'hash': instance.hash,
      'shortHash': instance.shortHash,
      'commit': instance.commit,
      'buildDate': instance.buildDate,
      'runtime': instance.runtime,
      'os': instance.os,
      'hostname': instance.hostname,
      'startedAt': instance.startedAt,
      'uptimeSec': instance.uptimeSec,
    };
