// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'model_selection.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ModelSelectionCWProxy {
  ModelSelection mode(ModelSelectionModeEnum mode);

  ModelSelection profileId(String? profileId);

  ModelSelection profileText(String? profileText);

  ModelSelection modelRef(String? modelRef);

  ModelSelection reasoningEffort(
    ModelSelectionReasoningEffortEnum? reasoningEffort,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ModelSelection(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ModelSelection(...).copyWith(id: 12, name: "My name")
  /// ````
  ModelSelection call({
    ModelSelectionModeEnum mode,
    String? profileId,
    String? profileText,
    String? modelRef,
    ModelSelectionReasoningEffortEnum? reasoningEffort,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfModelSelection.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfModelSelection.copyWith.fieldName(...)`
class _$ModelSelectionCWProxyImpl implements _$ModelSelectionCWProxy {
  const _$ModelSelectionCWProxyImpl(this._value);

  final ModelSelection _value;

  @override
  ModelSelection mode(ModelSelectionModeEnum mode) => this(mode: mode);

  @override
  ModelSelection profileId(String? profileId) => this(profileId: profileId);

  @override
  ModelSelection profileText(String? profileText) =>
      this(profileText: profileText);

  @override
  ModelSelection modelRef(String? modelRef) => this(modelRef: modelRef);

  @override
  ModelSelection reasoningEffort(
    ModelSelectionReasoningEffortEnum? reasoningEffort,
  ) => this(reasoningEffort: reasoningEffort);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ModelSelection(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ModelSelection(...).copyWith(id: 12, name: "My name")
  /// ````
  ModelSelection call({
    Object? mode = const $CopyWithPlaceholder(),
    Object? profileId = const $CopyWithPlaceholder(),
    Object? profileText = const $CopyWithPlaceholder(),
    Object? modelRef = const $CopyWithPlaceholder(),
    Object? reasoningEffort = const $CopyWithPlaceholder(),
  }) {
    return ModelSelection(
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as ModelSelectionModeEnum,
      profileId: profileId == const $CopyWithPlaceholder()
          ? _value.profileId
          // ignore: cast_nullable_to_non_nullable
          : profileId as String?,
      profileText: profileText == const $CopyWithPlaceholder()
          ? _value.profileText
          // ignore: cast_nullable_to_non_nullable
          : profileText as String?,
      modelRef: modelRef == const $CopyWithPlaceholder()
          ? _value.modelRef
          // ignore: cast_nullable_to_non_nullable
          : modelRef as String?,
      reasoningEffort: reasoningEffort == const $CopyWithPlaceholder()
          ? _value.reasoningEffort
          // ignore: cast_nullable_to_non_nullable
          : reasoningEffort as ModelSelectionReasoningEffortEnum?,
    );
  }
}

extension $ModelSelectionCopyWith on ModelSelection {
  /// Returns a callable class that can be used as follows: `instanceOfModelSelection.copyWith(...)` or like so:`instanceOfModelSelection.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ModelSelectionCWProxy get copyWith => _$ModelSelectionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ModelSelection _$ModelSelectionFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ModelSelection',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['mode']);
        final val = ModelSelection(
          mode: $checkedConvert(
            'mode',
            (v) => $enumDecode(_$ModelSelectionModeEnumEnumMap, v),
          ),
          profileId: $checkedConvert('profile_id', (v) => v as String?),
          profileText: $checkedConvert('profile_text', (v) => v as String?),
          modelRef: $checkedConvert('model_ref', (v) => v as String?),
          reasoningEffort: $checkedConvert(
            'reasoning_effort',
            (v) => $enumDecodeNullable(
              _$ModelSelectionReasoningEffortEnumEnumMap,
              v,
            ),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'profileId': 'profile_id',
        'profileText': 'profile_text',
        'modelRef': 'model_ref',
        'reasoningEffort': 'reasoning_effort',
      },
    );

Map<String, dynamic> _$ModelSelectionToJson(ModelSelection instance) =>
    <String, dynamic>{
      'mode': _$ModelSelectionModeEnumEnumMap[instance.mode]!,
      'profile_id': ?instance.profileId,
      'profile_text': ?instance.profileText,
      'model_ref': ?instance.modelRef,
      'reasoning_effort':
          ?_$ModelSelectionReasoningEffortEnumEnumMap[instance.reasoningEffort],
    };

const _$ModelSelectionModeEnumEnumMap = {
  ModelSelectionModeEnum.cloud: 'cloud',
  ModelSelectionModeEnum.profile: 'profile',
  ModelSelectionModeEnum.manual: 'manual',
};

const _$ModelSelectionReasoningEffortEnumEnumMap = {
  ModelSelectionReasoningEffortEnum.auto: 'auto',
  ModelSelectionReasoningEffortEnum.none: 'none',
  ModelSelectionReasoningEffortEnum.low: 'low',
  ModelSelectionReasoningEffortEnum.medium: 'medium',
  ModelSelectionReasoningEffortEnum.high: 'high',
  ModelSelectionReasoningEffortEnum.max: 'max',
};
