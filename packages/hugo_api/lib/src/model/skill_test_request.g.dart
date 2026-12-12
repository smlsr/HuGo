// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_test_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillTestRequestCWProxy {
  SkillTestRequest mode(String? mode);

  SkillTestRequest deviceId(String? deviceId);

  SkillTestRequest botId(String? botId);

  SkillTestRequest scriptPath(String? scriptPath);

  SkillTestRequest inputs(Map<String, Object?>? inputs);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillTestRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillTestRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillTestRequest call({
    String? mode,
    String? deviceId,
    String? botId,
    String? scriptPath,
    Map<String, Object?>? inputs,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillTestRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillTestRequest.copyWith.fieldName(...)`
class _$SkillTestRequestCWProxyImpl implements _$SkillTestRequestCWProxy {
  const _$SkillTestRequestCWProxyImpl(this._value);

  final SkillTestRequest _value;

  @override
  SkillTestRequest mode(String? mode) => this(mode: mode);

  @override
  SkillTestRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  SkillTestRequest botId(String? botId) => this(botId: botId);

  @override
  SkillTestRequest scriptPath(String? scriptPath) =>
      this(scriptPath: scriptPath);

  @override
  SkillTestRequest inputs(Map<String, Object?>? inputs) => this(inputs: inputs);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillTestRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillTestRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillTestRequest call({
    Object? mode = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? scriptPath = const $CopyWithPlaceholder(),
    Object? inputs = const $CopyWithPlaceholder(),
  }) {
    return SkillTestRequest(
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as String?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      scriptPath: scriptPath == const $CopyWithPlaceholder()
          ? _value.scriptPath
          // ignore: cast_nullable_to_non_nullable
          : scriptPath as String?,
      inputs: inputs == const $CopyWithPlaceholder()
          ? _value.inputs
          // ignore: cast_nullable_to_non_nullable
          : inputs as Map<String, Object?>?,
    );
  }
}

extension $SkillTestRequestCopyWith on SkillTestRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSkillTestRequest.copyWith(...)` or like so:`instanceOfSkillTestRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillTestRequestCWProxy get copyWith => _$SkillTestRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillTestRequest _$SkillTestRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SkillTestRequest',
      json,
      ($checkedConvert) {
        final val = SkillTestRequest(
          mode: $checkedConvert('mode', (v) => v as String?),
          deviceId: $checkedConvert('device_id', (v) => v as String?),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          scriptPath: $checkedConvert('script_path', (v) => v as String?),
          inputs: $checkedConvert('inputs', (v) => v as Map<String, dynamic>?),
        );
        return val;
      },
      fieldKeyMap: const {
        'deviceId': 'device_id',
        'botId': 'bot_id',
        'scriptPath': 'script_path',
      },
    );

Map<String, dynamic> _$SkillTestRequestToJson(SkillTestRequest instance) =>
    <String, dynamic>{
      'mode': ?instance.mode,
      'device_id': ?instance.deviceId,
      'bot_id': ?instance.botId,
      'script_path': ?instance.scriptPath,
      'inputs': ?instance.inputs,
    };
