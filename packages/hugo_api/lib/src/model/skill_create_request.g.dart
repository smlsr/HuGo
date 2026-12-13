// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillCreateRequestCWProxy {
  SkillCreateRequest botId(String? botId);

  SkillCreateRequest scope(String? scope);

  SkillCreateRequest source_(String? source_);

  SkillCreateRequest enabled(bool? enabled);

  SkillCreateRequest skillMd(String? skillMd);

  SkillCreateRequest manifest(Map<String, Object?>? manifest);

  SkillCreateRequest replayYaml(String? replayYaml);

  SkillCreateRequest files(List<SkillFileInput>? files);

  SkillCreateRequest expectedDigest(String? expectedDigest);

  SkillCreateRequest deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillCreateRequest call({
    String? botId,
    String? scope,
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

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillCreateRequest.copyWith.fieldName(...)`
class _$SkillCreateRequestCWProxyImpl implements _$SkillCreateRequestCWProxy {
  const _$SkillCreateRequestCWProxyImpl(this._value);

  final SkillCreateRequest _value;

  @override
  SkillCreateRequest botId(String? botId) => this(botId: botId);

  @override
  SkillCreateRequest scope(String? scope) => this(scope: scope);

  @override
  SkillCreateRequest source_(String? source_) => this(source_: source_);

  @override
  SkillCreateRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  SkillCreateRequest skillMd(String? skillMd) => this(skillMd: skillMd);

  @override
  SkillCreateRequest manifest(Map<String, Object?>? manifest) =>
      this(manifest: manifest);

  @override
  SkillCreateRequest replayYaml(String? replayYaml) =>
      this(replayYaml: replayYaml);

  @override
  SkillCreateRequest files(List<SkillFileInput>? files) => this(files: files);

  @override
  SkillCreateRequest expectedDigest(String? expectedDigest) =>
      this(expectedDigest: expectedDigest);

  @override
  SkillCreateRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillCreateRequest call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? source_ = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? skillMd = const $CopyWithPlaceholder(),
    Object? manifest = const $CopyWithPlaceholder(),
    Object? replayYaml = const $CopyWithPlaceholder(),
    Object? files = const $CopyWithPlaceholder(),
    Object? expectedDigest = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return SkillCreateRequest(
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as String?,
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

extension $SkillCreateRequestCopyWith on SkillCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSkillCreateRequest.copyWith(...)` or like so:`instanceOfSkillCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillCreateRequestCWProxy get copyWith =>
      _$SkillCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillCreateRequest _$SkillCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SkillCreateRequest',
  json,
  ($checkedConvert) {
    final val = SkillCreateRequest(
      botId: $checkedConvert('bot_id', (v) => v as String?),
      scope: $checkedConvert('scope', (v) => v as String?),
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
    'botId': 'bot_id',
    'source_': 'source',
    'skillMd': 'skill_md',
    'replayYaml': 'replay_yaml',
    'expectedDigest': 'expected_digest',
    'deviceId': 'device_id',
  },
);

Map<String, dynamic> _$SkillCreateRequestToJson(SkillCreateRequest instance) =>
    <String, dynamic>{
      'bot_id': ?instance.botId,
      'scope': ?instance.scope,
      'source': ?instance.source_,
      'enabled': ?instance.enabled,
      'skill_md': ?instance.skillMd,
      'manifest': ?instance.manifest,
      'replay_yaml': ?instance.replayYaml,
      'files': ?instance.files?.map((e) => e.toJson()).toList(),
      'expected_digest': ?instance.expectedDigest,
      'device_id': ?instance.deviceId,
    };
