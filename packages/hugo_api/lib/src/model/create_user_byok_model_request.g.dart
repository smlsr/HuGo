// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_user_byok_model_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateUserByokModelRequestCWProxy {
  CreateUserByokModelRequest keyId(String keyId);

  CreateUserByokModelRequest modelId(String modelId);

  CreateUserByokModelRequest displayName(String displayName);

  CreateUserByokModelRequest enabled(bool? enabled);

  CreateUserByokModelRequest supportsTools(bool? supportsTools);

  CreateUserByokModelRequest supportsVision(bool? supportsVision);

  CreateUserByokModelRequest contextWindow(int? contextWindow);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateUserByokModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateUserByokModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateUserByokModelRequest call({
    String keyId,
    String modelId,
    String displayName,
    bool? enabled,
    bool? supportsTools,
    bool? supportsVision,
    int? contextWindow,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateUserByokModelRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateUserByokModelRequest.copyWith.fieldName(...)`
class _$CreateUserByokModelRequestCWProxyImpl
    implements _$CreateUserByokModelRequestCWProxy {
  const _$CreateUserByokModelRequestCWProxyImpl(this._value);

  final CreateUserByokModelRequest _value;

  @override
  CreateUserByokModelRequest keyId(String keyId) => this(keyId: keyId);

  @override
  CreateUserByokModelRequest modelId(String modelId) => this(modelId: modelId);

  @override
  CreateUserByokModelRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  CreateUserByokModelRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  CreateUserByokModelRequest supportsTools(bool? supportsTools) =>
      this(supportsTools: supportsTools);

  @override
  CreateUserByokModelRequest supportsVision(bool? supportsVision) =>
      this(supportsVision: supportsVision);

  @override
  CreateUserByokModelRequest contextWindow(int? contextWindow) =>
      this(contextWindow: contextWindow);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateUserByokModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateUserByokModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateUserByokModelRequest call({
    Object? keyId = const $CopyWithPlaceholder(),
    Object? modelId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? supportsTools = const $CopyWithPlaceholder(),
    Object? supportsVision = const $CopyWithPlaceholder(),
    Object? contextWindow = const $CopyWithPlaceholder(),
  }) {
    return CreateUserByokModelRequest(
      keyId: keyId == const $CopyWithPlaceholder()
          ? _value.keyId
          // ignore: cast_nullable_to_non_nullable
          : keyId as String,
      modelId: modelId == const $CopyWithPlaceholder()
          ? _value.modelId
          // ignore: cast_nullable_to_non_nullable
          : modelId as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
      supportsTools: supportsTools == const $CopyWithPlaceholder()
          ? _value.supportsTools
          // ignore: cast_nullable_to_non_nullable
          : supportsTools as bool?,
      supportsVision: supportsVision == const $CopyWithPlaceholder()
          ? _value.supportsVision
          // ignore: cast_nullable_to_non_nullable
          : supportsVision as bool?,
      contextWindow: contextWindow == const $CopyWithPlaceholder()
          ? _value.contextWindow
          // ignore: cast_nullable_to_non_nullable
          : contextWindow as int?,
    );
  }
}

extension $CreateUserByokModelRequestCopyWith on CreateUserByokModelRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateUserByokModelRequest.copyWith(...)` or like so:`instanceOfCreateUserByokModelRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateUserByokModelRequestCWProxy get copyWith =>
      _$CreateUserByokModelRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateUserByokModelRequest _$CreateUserByokModelRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateUserByokModelRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['key_id', 'model_id', 'display_name'],
    );
    final val = CreateUserByokModelRequest(
      keyId: $checkedConvert('key_id', (v) => v as String),
      modelId: $checkedConvert('model_id', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
      supportsTools: $checkedConvert('supports_tools', (v) => v as bool?),
      supportsVision: $checkedConvert('supports_vision', (v) => v as bool?),
      contextWindow: $checkedConvert(
        'context_window',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'keyId': 'key_id',
    'modelId': 'model_id',
    'displayName': 'display_name',
    'supportsTools': 'supports_tools',
    'supportsVision': 'supports_vision',
    'contextWindow': 'context_window',
  },
);

Map<String, dynamic> _$CreateUserByokModelRequestToJson(
  CreateUserByokModelRequest instance,
) => <String, dynamic>{
  'key_id': instance.keyId,
  'model_id': instance.modelId,
  'display_name': instance.displayName,
  'enabled': ?instance.enabled,
  'supports_tools': ?instance.supportsTools,
  'supports_vision': ?instance.supportsVision,
  'context_window': ?instance.contextWindow,
};
