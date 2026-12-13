// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'update_model_profile_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpdateModelProfileRequestCWProxy {
  UpdateModelProfileRequest version(int version);

  UpdateModelProfileRequest slug(String? slug);

  UpdateModelProfileRequest name(String? name);

  UpdateModelProfileRequest description(String? description);

  UpdateModelProfileRequest instructions(String? instructions);

  UpdateModelProfileRequest fallbackModelRef(String? fallbackModelRef);

  UpdateModelProfileRequest defaultReasoningEffort(
    ModelReasoningEffort? defaultReasoningEffort,
  );

  UpdateModelProfileRequest isDefault(bool? isDefault);

  UpdateModelProfileRequest lockedByOrg(bool? lockedByOrg);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateModelProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateModelProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateModelProfileRequest call({
    int version,
    String? slug,
    String? name,
    String? description,
    String? instructions,
    String? fallbackModelRef,
    ModelReasoningEffort? defaultReasoningEffort,
    bool? isDefault,
    bool? lockedByOrg,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpdateModelProfileRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpdateModelProfileRequest.copyWith.fieldName(...)`
class _$UpdateModelProfileRequestCWProxyImpl
    implements _$UpdateModelProfileRequestCWProxy {
  const _$UpdateModelProfileRequestCWProxyImpl(this._value);

  final UpdateModelProfileRequest _value;

  @override
  UpdateModelProfileRequest version(int version) => this(version: version);

  @override
  UpdateModelProfileRequest slug(String? slug) => this(slug: slug);

  @override
  UpdateModelProfileRequest name(String? name) => this(name: name);

  @override
  UpdateModelProfileRequest description(String? description) =>
      this(description: description);

  @override
  UpdateModelProfileRequest instructions(String? instructions) =>
      this(instructions: instructions);

  @override
  UpdateModelProfileRequest fallbackModelRef(String? fallbackModelRef) =>
      this(fallbackModelRef: fallbackModelRef);

  @override
  UpdateModelProfileRequest defaultReasoningEffort(
    ModelReasoningEffort? defaultReasoningEffort,
  ) => this(defaultReasoningEffort: defaultReasoningEffort);

  @override
  UpdateModelProfileRequest isDefault(bool? isDefault) =>
      this(isDefault: isDefault);

  @override
  UpdateModelProfileRequest lockedByOrg(bool? lockedByOrg) =>
      this(lockedByOrg: lockedByOrg);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpdateModelProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpdateModelProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpdateModelProfileRequest call({
    Object? version = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? instructions = const $CopyWithPlaceholder(),
    Object? fallbackModelRef = const $CopyWithPlaceholder(),
    Object? defaultReasoningEffort = const $CopyWithPlaceholder(),
    Object? isDefault = const $CopyWithPlaceholder(),
    Object? lockedByOrg = const $CopyWithPlaceholder(),
  }) {
    return UpdateModelProfileRequest(
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      instructions: instructions == const $CopyWithPlaceholder()
          ? _value.instructions
          // ignore: cast_nullable_to_non_nullable
          : instructions as String?,
      fallbackModelRef: fallbackModelRef == const $CopyWithPlaceholder()
          ? _value.fallbackModelRef
          // ignore: cast_nullable_to_non_nullable
          : fallbackModelRef as String?,
      defaultReasoningEffort:
          defaultReasoningEffort == const $CopyWithPlaceholder()
          ? _value.defaultReasoningEffort
          // ignore: cast_nullable_to_non_nullable
          : defaultReasoningEffort as ModelReasoningEffort?,
      isDefault: isDefault == const $CopyWithPlaceholder()
          ? _value.isDefault
          // ignore: cast_nullable_to_non_nullable
          : isDefault as bool?,
      lockedByOrg: lockedByOrg == const $CopyWithPlaceholder()
          ? _value.lockedByOrg
          // ignore: cast_nullable_to_non_nullable
          : lockedByOrg as bool?,
    );
  }
}

extension $UpdateModelProfileRequestCopyWith on UpdateModelProfileRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpdateModelProfileRequest.copyWith(...)` or like so:`instanceOfUpdateModelProfileRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpdateModelProfileRequestCWProxy get copyWith =>
      _$UpdateModelProfileRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpdateModelProfileRequest _$UpdateModelProfileRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpdateModelProfileRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['version']);
    final val = UpdateModelProfileRequest(
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      slug: $checkedConvert('slug', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      description: $checkedConvert('description', (v) => v as String?),
      instructions: $checkedConvert('instructions', (v) => v as String?),
      fallbackModelRef: $checkedConvert(
        'fallback_model_ref',
        (v) => v as String?,
      ),
      defaultReasoningEffort: $checkedConvert(
        'default_reasoning_effort',
        (v) => $enumDecodeNullable(_$ModelReasoningEffortEnumMap, v),
      ),
      isDefault: $checkedConvert('is_default', (v) => v as bool?),
      lockedByOrg: $checkedConvert('locked_by_org', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'fallbackModelRef': 'fallback_model_ref',
    'defaultReasoningEffort': 'default_reasoning_effort',
    'isDefault': 'is_default',
    'lockedByOrg': 'locked_by_org',
  },
);

Map<String, dynamic> _$UpdateModelProfileRequestToJson(
  UpdateModelProfileRequest instance,
) => <String, dynamic>{
  'version': instance.version,
  'slug': ?instance.slug,
  'name': ?instance.name,
  'description': ?instance.description,
  'instructions': ?instance.instructions,
  'fallback_model_ref': ?instance.fallbackModelRef,
  'default_reasoning_effort':
      ?_$ModelReasoningEffortEnumMap[instance.defaultReasoningEffort],
  'is_default': ?instance.isDefault,
  'locked_by_org': ?instance.lockedByOrg,
};

const _$ModelReasoningEffortEnumMap = {
  ModelReasoningEffort.auto: 'auto',
  ModelReasoningEffort.none: 'none',
  ModelReasoningEffort.low: 'low',
  ModelReasoningEffort.medium: 'medium',
  ModelReasoningEffort.high: 'high',
  ModelReasoningEffort.max: 'max',
};
