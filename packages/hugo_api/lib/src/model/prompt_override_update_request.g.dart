// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_override_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptOverrideUpdateRequestCWProxy {
  PromptOverrideUpdateRequest mode(PromptMergeMode? mode);

  PromptOverrideUpdateRequest template(String template);

  PromptOverrideUpdateRequest varsDefault(Map<String, Object?>? varsDefault);

  PromptOverrideUpdateRequest note(String? note);

  PromptOverrideUpdateRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideUpdateRequest call({
    PromptMergeMode? mode,
    String template,
    Map<String, Object?>? varsDefault,
    String? note,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptOverrideUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptOverrideUpdateRequest.copyWith.fieldName(...)`
class _$PromptOverrideUpdateRequestCWProxyImpl
    implements _$PromptOverrideUpdateRequestCWProxy {
  const _$PromptOverrideUpdateRequestCWProxyImpl(this._value);

  final PromptOverrideUpdateRequest _value;

  @override
  PromptOverrideUpdateRequest mode(PromptMergeMode? mode) => this(mode: mode);

  @override
  PromptOverrideUpdateRequest template(String template) =>
      this(template: template);

  @override
  PromptOverrideUpdateRequest varsDefault(Map<String, Object?>? varsDefault) =>
      this(varsDefault: varsDefault);

  @override
  PromptOverrideUpdateRequest note(String? note) => this(note: note);

  @override
  PromptOverrideUpdateRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideUpdateRequest call({
    Object? mode = const $CopyWithPlaceholder(),
    Object? template = const $CopyWithPlaceholder(),
    Object? varsDefault = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return PromptOverrideUpdateRequest(
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as PromptMergeMode?,
      template: template == const $CopyWithPlaceholder()
          ? _value.template
          // ignore: cast_nullable_to_non_nullable
          : template as String,
      varsDefault: varsDefault == const $CopyWithPlaceholder()
          ? _value.varsDefault
          // ignore: cast_nullable_to_non_nullable
          : varsDefault as Map<String, Object?>?,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $PromptOverrideUpdateRequestCopyWith on PromptOverrideUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPromptOverrideUpdateRequest.copyWith(...)` or like so:`instanceOfPromptOverrideUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptOverrideUpdateRequestCWProxy get copyWith =>
      _$PromptOverrideUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptOverrideUpdateRequest _$PromptOverrideUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PromptOverrideUpdateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['template']);
    final val = PromptOverrideUpdateRequest(
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecodeNullable(_$PromptMergeModeEnumMap, v),
      ),
      template: $checkedConvert('template', (v) => v as String),
      varsDefault: $checkedConvert(
        'vars_default',
        (v) => v as Map<String, dynamic>?,
      ),
      note: $checkedConvert('note', (v) => v as String?),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'varsDefault': 'vars_default',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$PromptOverrideUpdateRequestToJson(
  PromptOverrideUpdateRequest instance,
) => <String, dynamic>{
  'mode': ?_$PromptMergeModeEnumMap[instance.mode],
  'template': instance.template,
  'vars_default': ?instance.varsDefault,
  'note': ?instance.note,
  'expected_version': ?instance.expectedVersion,
};

const _$PromptMergeModeEnumMap = {
  PromptMergeMode.replace: 'replace',
  PromptMergeMode.append: 'append',
  PromptMergeMode.prepend: 'prepend',
  PromptMergeMode.disable: 'disable',
};
