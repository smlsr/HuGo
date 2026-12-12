// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_import_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillImportRequestCWProxy {
  SkillImportRequest url(String? url);

  SkillImportRequest ref(String? ref);

  SkillImportRequest commitSha(String? commitSha);

  SkillImportRequest subpath(String? subpath);

  SkillImportRequest selected(List<String>? selected);

  SkillImportRequest preview(bool? preview);

  SkillImportRequest botId(String? botId);

  SkillImportRequest scope(String? scope);

  SkillImportRequest deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillImportRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillImportRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillImportRequest call({
    String? url,
    String? ref,
    String? commitSha,
    String? subpath,
    List<String>? selected,
    bool? preview,
    String? botId,
    String? scope,
    String? deviceId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillImportRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillImportRequest.copyWith.fieldName(...)`
class _$SkillImportRequestCWProxyImpl implements _$SkillImportRequestCWProxy {
  const _$SkillImportRequestCWProxyImpl(this._value);

  final SkillImportRequest _value;

  @override
  SkillImportRequest url(String? url) => this(url: url);

  @override
  SkillImportRequest ref(String? ref) => this(ref: ref);

  @override
  SkillImportRequest commitSha(String? commitSha) => this(commitSha: commitSha);

  @override
  SkillImportRequest subpath(String? subpath) => this(subpath: subpath);

  @override
  SkillImportRequest selected(List<String>? selected) =>
      this(selected: selected);

  @override
  SkillImportRequest preview(bool? preview) => this(preview: preview);

  @override
  SkillImportRequest botId(String? botId) => this(botId: botId);

  @override
  SkillImportRequest scope(String? scope) => this(scope: scope);

  @override
  SkillImportRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillImportRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillImportRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillImportRequest call({
    Object? url = const $CopyWithPlaceholder(),
    Object? ref = const $CopyWithPlaceholder(),
    Object? commitSha = const $CopyWithPlaceholder(),
    Object? subpath = const $CopyWithPlaceholder(),
    Object? selected = const $CopyWithPlaceholder(),
    Object? preview = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return SkillImportRequest(
      url: url == const $CopyWithPlaceholder()
          ? _value.url
          // ignore: cast_nullable_to_non_nullable
          : url as String?,
      ref: ref == const $CopyWithPlaceholder()
          ? _value.ref
          // ignore: cast_nullable_to_non_nullable
          : ref as String?,
      commitSha: commitSha == const $CopyWithPlaceholder()
          ? _value.commitSha
          // ignore: cast_nullable_to_non_nullable
          : commitSha as String?,
      subpath: subpath == const $CopyWithPlaceholder()
          ? _value.subpath
          // ignore: cast_nullable_to_non_nullable
          : subpath as String?,
      selected: selected == const $CopyWithPlaceholder()
          ? _value.selected
          // ignore: cast_nullable_to_non_nullable
          : selected as List<String>?,
      preview: preview == const $CopyWithPlaceholder()
          ? _value.preview
          // ignore: cast_nullable_to_non_nullable
          : preview as bool?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
    );
  }
}

extension $SkillImportRequestCopyWith on SkillImportRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSkillImportRequest.copyWith(...)` or like so:`instanceOfSkillImportRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillImportRequestCWProxy get copyWith =>
      _$SkillImportRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillImportRequest _$SkillImportRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SkillImportRequest',
      json,
      ($checkedConvert) {
        final val = SkillImportRequest(
          url: $checkedConvert('url', (v) => v as String?),
          ref: $checkedConvert('ref', (v) => v as String?),
          commitSha: $checkedConvert('commit_sha', (v) => v as String?),
          subpath: $checkedConvert('subpath', (v) => v as String?),
          selected: $checkedConvert(
            'selected',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          preview: $checkedConvert('preview', (v) => v as bool?),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          scope: $checkedConvert('scope', (v) => v as String?),
          deviceId: $checkedConvert('device_id', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'commitSha': 'commit_sha',
        'botId': 'bot_id',
        'deviceId': 'device_id',
      },
    );

Map<String, dynamic> _$SkillImportRequestToJson(SkillImportRequest instance) =>
    <String, dynamic>{
      'url': ?instance.url,
      'ref': ?instance.ref,
      'commit_sha': ?instance.commitSha,
      'subpath': ?instance.subpath,
      'selected': ?instance.selected,
      'preview': ?instance.preview,
      'bot_id': ?instance.botId,
      'scope': ?instance.scope,
      'device_id': ?instance.deviceId,
    };
