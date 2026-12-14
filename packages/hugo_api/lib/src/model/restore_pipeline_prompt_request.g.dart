// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'restore_pipeline_prompt_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RestorePipelinePromptRequestCWProxy {
  RestorePipelinePromptRequest releaseNotes(String? releaseNotes);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RestorePipelinePromptRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RestorePipelinePromptRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RestorePipelinePromptRequest call({String? releaseNotes});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRestorePipelinePromptRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRestorePipelinePromptRequest.copyWith.fieldName(...)`
class _$RestorePipelinePromptRequestCWProxyImpl
    implements _$RestorePipelinePromptRequestCWProxy {
  const _$RestorePipelinePromptRequestCWProxyImpl(this._value);

  final RestorePipelinePromptRequest _value;

  @override
  RestorePipelinePromptRequest releaseNotes(String? releaseNotes) =>
      this(releaseNotes: releaseNotes);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RestorePipelinePromptRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RestorePipelinePromptRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RestorePipelinePromptRequest call({
    Object? releaseNotes = const $CopyWithPlaceholder(),
  }) {
    return RestorePipelinePromptRequest(
      releaseNotes: releaseNotes == const $CopyWithPlaceholder()
          ? _value.releaseNotes
          // ignore: cast_nullable_to_non_nullable
          : releaseNotes as String?,
    );
  }
}

extension $RestorePipelinePromptRequestCopyWith
    on RestorePipelinePromptRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRestorePipelinePromptRequest.copyWith(...)` or like so:`instanceOfRestorePipelinePromptRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RestorePipelinePromptRequestCWProxy get copyWith =>
      _$RestorePipelinePromptRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RestorePipelinePromptRequest _$RestorePipelinePromptRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RestorePipelinePromptRequest',
  json,
  ($checkedConvert) {
    final val = RestorePipelinePromptRequest(
      releaseNotes: $checkedConvert('release_notes', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'releaseNotes': 'release_notes'},
);

Map<String, dynamic> _$RestorePipelinePromptRequestToJson(
  RestorePipelinePromptRequest instance,
) => <String, dynamic>{'release_notes': ?instance.releaseNotes};
