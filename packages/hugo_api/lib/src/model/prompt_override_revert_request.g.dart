// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_override_revert_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptOverrideRevertRequestCWProxy {
  PromptOverrideRevertRequest version(int version);

  PromptOverrideRevertRequest note(String? note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideRevertRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideRevertRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideRevertRequest call({int version, String? note});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptOverrideRevertRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptOverrideRevertRequest.copyWith.fieldName(...)`
class _$PromptOverrideRevertRequestCWProxyImpl
    implements _$PromptOverrideRevertRequestCWProxy {
  const _$PromptOverrideRevertRequestCWProxyImpl(this._value);

  final PromptOverrideRevertRequest _value;

  @override
  PromptOverrideRevertRequest version(int version) => this(version: version);

  @override
  PromptOverrideRevertRequest note(String? note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideRevertRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideRevertRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideRevertRequest call({
    Object? version = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
  }) {
    return PromptOverrideRevertRequest(
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
    );
  }
}

extension $PromptOverrideRevertRequestCopyWith on PromptOverrideRevertRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPromptOverrideRevertRequest.copyWith(...)` or like so:`instanceOfPromptOverrideRevertRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptOverrideRevertRequestCWProxy get copyWith =>
      _$PromptOverrideRevertRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptOverrideRevertRequest _$PromptOverrideRevertRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PromptOverrideRevertRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['version']);
  final val = PromptOverrideRevertRequest(
    version: $checkedConvert('version', (v) => (v as num).toInt()),
    note: $checkedConvert('note', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$PromptOverrideRevertRequestToJson(
  PromptOverrideRevertRequest instance,
) => <String, dynamic>{'version': instance.version, 'note': ?instance.note};
