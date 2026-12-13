// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_model_profile_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateModelProfileRequestCWProxy {
  CreateModelProfileRequest scope(ModelProfileScope scope);

  CreateModelProfileRequest botId(String? botId);

  CreateModelProfileRequest slug(String slug);

  CreateModelProfileRequest name(String name);

  CreateModelProfileRequest description(String? description);

  CreateModelProfileRequest instructions(String instructions);

  CreateModelProfileRequest fallbackModelRef(String fallbackModelRef);

  CreateModelProfileRequest defaultReasoningEffort(
    ModelReasoningEffort? defaultReasoningEffort,
  );

  CreateModelProfileRequest isDefault(bool? isDefault);

  CreateModelProfileRequest lockedByOrg(bool? lockedByOrg);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateModelProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateModelProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateModelProfileRequest call({
    ModelProfileScope scope,
    String? botId,
    String slug,
    String name,
    String? description,
    String instructions,
    String fallbackModelRef,
    ModelReasoningEffort? defaultReasoningEffort,
    bool? isDefault,
    bool? lockedByOrg,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateModelProfileRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateModelProfileRequest.copyWith.fieldName(...)`
class _$CreateModelProfileRequestCWProxyImpl
    implements _$CreateModelProfileRequestCWProxy {
  const _$CreateModelProfileRequestCWProxyImpl(this._value);

  final CreateModelProfileRequest _value;

  @override
  CreateModelProfileRequest scope(ModelProfileScope scope) =>
      this(scope: scope);

  @override
  CreateModelProfileRequest botId(String? botId) => this(botId: botId);

  @override
  CreateModelProfileRequest slug(String slug) => this(slug: slug);

  @override
  CreateModelProfileRequest name(String name) => this(name: name);

  @override
  CreateModelProfileRequest description(String? description) =>
      this(description: description);

  @override
  CreateModelProfileRequest instructions(String instructions) =>
      this(instructions: instructions);

  @override
  CreateModelProfileRequest fallbackModelRef(String fallbackModelRef) =>
      this(fallbackModelRef: fallbackModelRef);

  @override
  CreateModelProfileRequest defaultReasoningEffort(
    ModelReasoningEffort? defaultReasoningEffort,
  ) => this(defaultReasoningEffort: defaultReasoningEffort);

  @override
  CreateModelProfileRequest isDefault(bool? isDefault) =>
      this(isDefault: isDefault);

  @override
  CreateModelProfileRequest lockedByOrg(bool? lockedByOrg) =>
      this(lockedByOrg: lockedByOrg);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateModelProfileRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateModelProfileRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateModelProfileRequest call({
    Object? scope = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? instructions = const $CopyWithPlaceholder(),
    Object? fallbackModelRef = const $CopyWithPlaceholder(),
    Object? defaultReasoningEffort = const $CopyWithPlaceholder(),
    Object? isDefault = const $CopyWithPlaceholder(),
    Object? lockedByOrg = const $CopyWithPlaceholder(),
  }) {
    return CreateModelProfileRequest(
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as ModelProfileScope,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      instructions: instructions == const $CopyWithPlaceholder()
          ? _value.instructions
          // ignore: cast_nullable_to_non_nullable
          : instructions as String,
      fallbackModelRef: fallbackModelRef == const $CopyWithPlaceholder()
          ? _value.fallbackModelRef
          // ignore: cast_nullable_to_non_nullable
          : fallbackModelRef as String,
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

extension $CreateModelProfileRequestCopyWith on CreateModelProfileRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateModelProfileRequest.copyWith(...)` or like so:`instanceOfCreateModelProfileRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateModelProfileRequestCWProxy get copyWith =>
      _$CreateModelProfileRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateModelProfileRequest _$CreateModelProfileRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateModelProfileRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'scope',
        'slug',
        'name',
        'instructions',
        'fallback_model_ref',
      ],
    );
    final val = CreateModelProfileRequest(
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecode(_$ModelProfileScopeEnumMap, v),
      ),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      slug: $checkedConvert('slug', (v) => v as String),
      name: $checkedConvert('name', (v) => v as String),
      description: $checkedConvert('description', (v) => v as String?),
      instructions: $checkedConvert('instructions', (v) => v as String),
      fallbackModelRef: $checkedConvert(
        'fallback_model_ref',
        (v) => v as String,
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
    'botId': 'bot_id',
    'fallbackModelRef': 'fallback_model_ref',
    'defaultReasoningEffort': 'default_reasoning_effort',
    'isDefault': 'is_default',
    'lockedByOrg': 'locked_by_org',
  },
);

Map<String, dynamic> _$CreateModelProfileRequestToJson(
  CreateModelProfileRequest instance,
) => <String, dynamic>{
  'scope': _$ModelProfileScopeEnumMap[instance.scope]!,
  'bot_id': ?instance.botId,
  'slug': instance.slug,
  'name': instance.name,
  'description': ?instance.description,
  'instructions': instance.instructions,
  'fallback_model_ref': instance.fallbackModelRef,
  'default_reasoning_effort':
      ?_$ModelReasoningEffortEnumMap[instance.defaultReasoningEffort],
  'is_default': ?instance.isDefault,
  'locked_by_org': ?instance.lockedByOrg,
};

const _$ModelProfileScopeEnumMap = {
  ModelProfileScope.user: 'user',
  ModelProfileScope.bot: 'bot',
  ModelProfileScope.account: 'account',
};

const _$ModelReasoningEffortEnumMap = {
  ModelReasoningEffort.auto: 'auto',
  ModelReasoningEffort.none: 'none',
  ModelReasoningEffort.low: 'low',
  ModelReasoningEffort.medium: 'medium',
  ModelReasoningEffort.high: 'high',
  ModelReasoningEffort.max: 'max',
};
