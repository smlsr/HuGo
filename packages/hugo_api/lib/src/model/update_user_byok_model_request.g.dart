// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'update_user_byok_model_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpdateUserByokModelRequestCWProxy {
  UpdateUserByokModelRequest displayName(String? displayName);

  UpdateUserByokModelRequest enabled(bool? enabled);

  UpdateUserByokModelRequest supportsTools(bool? supportsTools);

  UpdateUserByokModelRequest supportsVision(bool? supportsVision);

  UpdateUserByokModelRequest contextWindow(int? contextWindow);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateUserByokModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateUserByokModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateUserByokModelRequest call({
    String? displayName,
    bool? enabled,
    bool? supportsTools,
    bool? supportsVision,
    int? contextWindow,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpdateUserByokModelRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpdateUserByokModelRequest.copyWith.fieldName(...)`
class _$UpdateUserByokModelRequestCWProxyImpl
    implements _$UpdateUserByokModelRequestCWProxy {
  const _$UpdateUserByokModelRequestCWProxyImpl(this._value);

  final UpdateUserByokModelRequest _value;

  @override
  UpdateUserByokModelRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  UpdateUserByokModelRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  UpdateUserByokModelRequest supportsTools(bool? supportsTools) =>
      this(supportsTools: supportsTools);

  @override
  UpdateUserByokModelRequest supportsVision(bool? supportsVision) =>
      this(supportsVision: supportsVision);

  @override
  UpdateUserByokModelRequest contextWindow(int? contextWindow) =>
      this(contextWindow: contextWindow);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateUserByokModelRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateUserByokModelRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateUserByokModelRequest call({
    Object? displayName = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? supportsTools = const $CopyWithPlaceholder(),
    Object? supportsVision = const $CopyWithPlaceholder(),
    Object? contextWindow = const $CopyWithPlaceholder(),
  }) {
    return UpdateUserByokModelRequest(
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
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

extension $UpdateUserByokModelRequestCopyWith on UpdateUserByokModelRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpdateUserByokModelRequest.copyWith(...)` or like so:`instanceOfUpdateUserByokModelRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpdateUserByokModelRequestCWProxy get copyWith =>
      _$UpdateUserByokModelRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpdateUserByokModelRequest _$UpdateUserByokModelRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpdateUserByokModelRequest',
  json,
  ($checkedConvert) {
    final val = UpdateUserByokModelRequest(
      displayName: $checkedConvert('display_name', (v) => v as String?),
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
    'displayName': 'display_name',
    'supportsTools': 'supports_tools',
    'supportsVision': 'supports_vision',
    'contextWindow': 'context_window',
  },
);

Map<String, dynamic> _$UpdateUserByokModelRequestToJson(
  UpdateUserByokModelRequest instance,
) => <String, dynamic>{
  'display_name': ?instance.displayName,
  'enabled': ?instance.enabled,
  'supports_tools': ?instance.supportsTools,
  'supports_vision': ?instance.supportsVision,
  'context_window': ?instance.contextWindow,
};
