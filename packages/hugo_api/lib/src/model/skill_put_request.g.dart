// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillPutRequestCWProxy {
  SkillPutRequest baseRevision(int? baseRevision);

  SkillPutRequest source_(String? source_);

  SkillPutRequest enabled(bool? enabled);

  SkillPutRequest skillMd(String? skillMd);

  SkillPutRequest manifest(Map<String, Object?>? manifest);

  SkillPutRequest replayYaml(String? replayYaml);

  SkillPutRequest files(List<SkillFileInput>? files);

  SkillPutRequest expectedDigest(String? expectedDigest);

  SkillPutRequest deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillPutRequest call({
    int? baseRevision,
    String? source_,
    bool? enabled,
    String? skillMd,
    Map<String, Object?>? manifest,
    String? replayYaml,
    List<SkillFileInput>? files,
    String? expectedDigest,
    String? deviceId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillPutRequest.copyWith.fieldName(...)`
class _$SkillPutRequestCWProxyImpl implements _$SkillPutRequestCWProxy {
  const _$SkillPutRequestCWProxyImpl(this._value);

  final SkillPutRequest _value;

  @override
  SkillPutRequest baseRevision(int? baseRevision) =>
      this(baseRevision: baseRevision);

  @override
  SkillPutRequest source_(String? source_) => this(source_: source_);

  @override
  SkillPutRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  SkillPutRequest skillMd(String? skillMd) => this(skillMd: skillMd);

  @override
  SkillPutRequest manifest(Map<String, Object?>? manifest) =>
      this(manifest: manifest);

  @override
  SkillPutRequest replayYaml(String? replayYaml) =>
      this(replayYaml: replayYaml);

  @override
  SkillPutRequest files(List<SkillFileInput>? files) => this(files: files);

  @override
  SkillPutRequest expectedDigest(String? expectedDigest) =>
      this(expectedDigest: expectedDigest);

  @override
  SkillPutRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillPutRequest call({
    Object? baseRevision = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? skillMd = const $CopyWithPlaceholder(),
    Object? manifest = const $CopyWithPlaceholder(),
    Object? replayYaml = const $CopyWithPlaceholder(),
    Object? files = const $CopyWithPlaceholder(),
    Object? expectedDigest = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return SkillPutRequest(
      baseRevision: baseRevision == const $CopyWithPlaceholder()
          ? _value.baseRevision
          // ignore: cast_nullable_to_non_nullable
          : baseRevision as int?,
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as String?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      skillMd: skillMd == const $CopyWithPlaceholder()
          ? _value.skillMd
          // ignore: cast_nullable_to_non_nullable
          : skillMd as String?,
      manifest: manifest == const $CopyWithPlaceholder()
          ? _value.manifest
          // ignore: cast_nullable_to_non_nullable
          : manifest as Map<String, Object?>?,
      replayYaml: replayYaml == const $CopyWithPlaceholder()
          ? _value.replayYaml
          // ignore: cast_nullable_to_non_nullable
          : replayYaml as String?,
      files: files == const $CopyWithPlaceholder()
          ? _value.files
          // ignore: cast_nullable_to_non_nullable
          : files as List<SkillFileInput>?,
      expectedDigest: expectedDigest == const $CopyWithPlaceholder()
          ? _value.expectedDigest
          // ignore: cast_nullable_to_non_nullable
          : expectedDigest as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
    );
  }
}

extension $SkillPutRequestCopyWith on SkillPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSkillPutRequest.copyWith(...)` or like so:`instanceOfSkillPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillPutRequestCWProxy get copyWith => _$SkillPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillPutRequest _$SkillPutRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SkillPutRequest',
  json,
  ($checkedConvert) {
    final val = SkillPutRequest(
      baseRevision: $checkedConvert(
        'base_revision',
        (v) => (v as num?)?.toInt(),
      ),
      source_: $checkedConvert('source', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      skillMd: $checkedConvert('skill_md', (v) => v as String?),
      manifest: $checkedConvert('manifest', (v) => v as Map<String, dynamic>?),
      replayYaml: $checkedConvert('replay_yaml', (v) => v as String?),
      files: $checkedConvert(
        'files',
        (v) => (v as List<dynamic>?)
            ?.map((e) => SkillFileInput.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      expectedDigest: $checkedConvert('expected_digest', (v) => v as String?),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'baseRevision': 'base_revision',
    'source_': 'source',
    'skillMd': 'skill_md',
    'replayYaml': 'replay_yaml',
    'expectedDigest': 'expected_digest',
    'deviceId': 'device_id',
  },
);

Map<String, dynamic> _$SkillPutRequestToJson(SkillPutRequest instance) =>
    <String, dynamic>{
      'base_revision': ?instance.baseRevision,
      'source': ?instance.source_,
      'enabled': ?instance.enabled,
      'skill_md': ?instance.skillMd,
      'manifest': ?instance.manifest,
      'replay_yaml': ?instance.replayYaml,
      'files': ?instance.files?.map((e) => e.toJson()).toList(),
      'expected_digest': ?instance.expectedDigest,
      'device_id': ?instance.deviceId,
    };
