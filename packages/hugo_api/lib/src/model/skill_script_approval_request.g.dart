// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_script_approval_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillScriptApprovalRequestCWProxy {
  SkillScriptApprovalRequest scriptPath(String scriptPath);

  SkillScriptApprovalRequest scriptSha256(String scriptSha256);

  SkillScriptApprovalRequest runtime(String runtime);

  SkillScriptApprovalRequest revision(int? revision);

  SkillScriptApprovalRequest deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillScriptApprovalRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillScriptApprovalRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillScriptApprovalRequest call({
    String scriptPath,
    String scriptSha256,
    String runtime,
    int? revision,
    String? deviceId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillScriptApprovalRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillScriptApprovalRequest.copyWith.fieldName(...)`
class _$SkillScriptApprovalRequestCWProxyImpl
    implements _$SkillScriptApprovalRequestCWProxy {
  const _$SkillScriptApprovalRequestCWProxyImpl(this._value);

  final SkillScriptApprovalRequest _value;

  @override
  SkillScriptApprovalRequest scriptPath(String scriptPath) =>
      this(scriptPath: scriptPath);

  @override
  SkillScriptApprovalRequest scriptSha256(String scriptSha256) =>
      this(scriptSha256: scriptSha256);

  @override
  SkillScriptApprovalRequest runtime(String runtime) => this(runtime: runtime);

  @override
  SkillScriptApprovalRequest revision(int? revision) =>
      this(revision: revision);

  @override
  SkillScriptApprovalRequest deviceId(String? deviceId) =>
      this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillScriptApprovalRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillScriptApprovalRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillScriptApprovalRequest call({
    Object? scriptPath = const $CopyWithPlaceholder(),
    Object? scriptSha256 = const $CopyWithPlaceholder(),
    Object? runtime = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return SkillScriptApprovalRequest(
      scriptPath: scriptPath == const $CopyWithPlaceholder()
          ? _value.scriptPath
          // ignore: cast_nullable_to_non_nullable
          : scriptPath as String,
      scriptSha256: scriptSha256 == const $CopyWithPlaceholder()
          ? _value.scriptSha256
          // ignore: cast_nullable_to_non_nullable
          : scriptSha256 as String,
      runtime: runtime == const $CopyWithPlaceholder()
          ? _value.runtime
          // ignore: cast_nullable_to_non_nullable
          : runtime as String,
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as int?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
    );
  }
}

extension $SkillScriptApprovalRequestCopyWith on SkillScriptApprovalRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSkillScriptApprovalRequest.copyWith(...)` or like so:`instanceOfSkillScriptApprovalRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillScriptApprovalRequestCWProxy get copyWith =>
      _$SkillScriptApprovalRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillScriptApprovalRequest _$SkillScriptApprovalRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SkillScriptApprovalRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['script_path', 'script_sha256', 'runtime'],
    );
    final val = SkillScriptApprovalRequest(
      scriptPath: $checkedConvert('script_path', (v) => v as String),
      scriptSha256: $checkedConvert('script_sha256', (v) => v as String),
      runtime: $checkedConvert('runtime', (v) => v as String),
      revision: $checkedConvert('revision', (v) => (v as num?)?.toInt()),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'scriptPath': 'script_path',
    'scriptSha256': 'script_sha256',
    'deviceId': 'device_id',
  },
);

Map<String, dynamic> _$SkillScriptApprovalRequestToJson(
  SkillScriptApprovalRequest instance,
) => <String, dynamic>{
  'script_path': instance.scriptPath,
  'script_sha256': instance.scriptSha256,
  'runtime': instance.runtime,
  'revision': ?instance.revision,
  'device_id': ?instance.deviceId,
};
