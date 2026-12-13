// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_config_validation_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformConfigValidationResultCWProxy {
  PlatformConfigValidationResult ok(bool? ok);

  PlatformConfigValidationResult messages(List<String>? messages);

  PlatformConfigValidationResult errors(
    List<PlatformOtelValidationError>? errors,
  );

  PlatformConfigValidationResult digest(String? digest);

  PlatformConfigValidationResult exporterMode(String? exporterMode);

  PlatformConfigValidationResult projectId(String? projectId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformConfigValidationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformConfigValidationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformConfigValidationResult call({
    bool? ok,
    List<String>? messages,
    List<PlatformOtelValidationError>? errors,
    String? digest,
    String? exporterMode,
    String? projectId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformConfigValidationResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformConfigValidationResult.copyWith.fieldName(...)`
class _$PlatformConfigValidationResultCWProxyImpl
    implements _$PlatformConfigValidationResultCWProxy {
  const _$PlatformConfigValidationResultCWProxyImpl(this._value);

  final PlatformConfigValidationResult _value;

  @override
  PlatformConfigValidationResult ok(bool? ok) => this(ok: ok);

  @override
  PlatformConfigValidationResult messages(List<String>? messages) =>
      this(messages: messages);

  @override
  PlatformConfigValidationResult errors(
    List<PlatformOtelValidationError>? errors,
  ) => this(errors: errors);

  @override
  PlatformConfigValidationResult digest(String? digest) => this(digest: digest);

  @override
  PlatformConfigValidationResult exporterMode(String? exporterMode) =>
      this(exporterMode: exporterMode);

  @override
  PlatformConfigValidationResult projectId(String? projectId) =>
      this(projectId: projectId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformConfigValidationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformConfigValidationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformConfigValidationResult call({
    Object? ok = const $CopyWithPlaceholder(),
    Object? messages = const $CopyWithPlaceholder(),
    Object? errors = const $CopyWithPlaceholder(),
    Object? digest = const $CopyWithPlaceholder(),
    Object? exporterMode = const $CopyWithPlaceholder(),
    Object? projectId = const $CopyWithPlaceholder(),
  }) {
    return PlatformConfigValidationResult(
      ok: ok == const $CopyWithPlaceholder()
          ? _value.ok
          // ignore: cast_nullable_to_non_nullable
          : ok as bool?,
      messages: messages == const $CopyWithPlaceholder()
          ? _value.messages
          // ignore: cast_nullable_to_non_nullable
          : messages as List<String>?,
      errors: errors == const $CopyWithPlaceholder()
          ? _value.errors
          // ignore: cast_nullable_to_non_nullable
          : errors as List<PlatformOtelValidationError>?,
      digest: digest == const $CopyWithPlaceholder()
          ? _value.digest
          // ignore: cast_nullable_to_non_nullable
          : digest as String?,
      exporterMode: exporterMode == const $CopyWithPlaceholder()
          ? _value.exporterMode
          // ignore: cast_nullable_to_non_nullable
          : exporterMode as String?,
      projectId: projectId == const $CopyWithPlaceholder()
          ? _value.projectId
          // ignore: cast_nullable_to_non_nullable
          : projectId as String?,
    );
  }
}

extension $PlatformConfigValidationResultCopyWith
    on PlatformConfigValidationResult {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformConfigValidationResult.copyWith(...)` or like so:`instanceOfPlatformConfigValidationResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformConfigValidationResultCWProxy get copyWith =>
      _$PlatformConfigValidationResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformConfigValidationResult _$PlatformConfigValidationResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformConfigValidationResult',
  json,
  ($checkedConvert) {
    final val = PlatformConfigValidationResult(
      ok: $checkedConvert('ok', (v) => v as bool?),
      messages: $checkedConvert(
        'messages',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      errors: $checkedConvert(
        'errors',
        (v) => (v as List<dynamic>?)
            ?.map(
              (e) => PlatformOtelValidationError.fromJson(
                e as Map<String, dynamic>,
              ),
            )
            .toList(),
      ),
      digest: $checkedConvert('digest', (v) => v as String?),
      exporterMode: $checkedConvert('exporter_mode', (v) => v as String?),
      projectId: $checkedConvert('project_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'exporterMode': 'exporter_mode',
    'projectId': 'project_id',
  },
);

Map<String, dynamic> _$PlatformConfigValidationResultToJson(
  PlatformConfigValidationResult instance,
) => <String, dynamic>{
  'ok': ?instance.ok,
  'messages': ?instance.messages,
  'errors': ?instance.errors?.map((e) => e.toJson()).toList(),
  'digest': ?instance.digest,
  'exporter_mode': ?instance.exporterMode,
  'project_id': ?instance.projectId,
};
