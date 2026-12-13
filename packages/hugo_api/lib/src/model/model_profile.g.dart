// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'model_profile.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ModelProfileCWProxy {
  ModelProfile id(String id);

  ModelProfile scope(ModelProfileScope scope);

  ModelProfile ownerUserId(String? ownerUserId);

  ModelProfile botId(String? botId);

  ModelProfile slug(String slug);

  ModelProfile name(String name);

  ModelProfile description(String? description);

  ModelProfile instructions(String instructions);

  ModelProfile fallbackModelRef(String fallbackModelRef);

  ModelProfile defaultReasoningEffort(
    ModelReasoningEffort defaultReasoningEffort,
  );

  ModelProfile isDefault(bool isDefault);

  ModelProfile lockedByOrg(bool lockedByOrg);

  ModelProfile version(int version);

  ModelProfile createdAt(DateTime createdAt);

  ModelProfile updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ModelProfile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ModelProfile(...).copyWith(id: 12, name: "My name")
  /// ````
  ModelProfile call({
    String id,
    ModelProfileScope scope,
    String? ownerUserId,
    String? botId,
    String slug,
    String name,
    String? description,
    String instructions,
    String fallbackModelRef,
    ModelReasoningEffort defaultReasoningEffort,
    bool isDefault,
    bool lockedByOrg,
    int version,
    DateTime createdAt,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfModelProfile.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfModelProfile.copyWith.fieldName(...)`
class _$ModelProfileCWProxyImpl implements _$ModelProfileCWProxy {
  const _$ModelProfileCWProxyImpl(this._value);

  final ModelProfile _value;

  @override
  ModelProfile id(String id) => this(id: id);

  @override
  ModelProfile scope(ModelProfileScope scope) => this(scope: scope);

  @override
  ModelProfile ownerUserId(String? ownerUserId) =>
      this(ownerUserId: ownerUserId);

  @override
  ModelProfile botId(String? botId) => this(botId: botId);

  @override
  ModelProfile slug(String slug) => this(slug: slug);

  @override
  ModelProfile name(String name) => this(name: name);

  @override
  ModelProfile description(String? description) =>
      this(description: description);

  @override
  ModelProfile instructions(String instructions) =>
      this(instructions: instructions);

  @override
  ModelProfile fallbackModelRef(String fallbackModelRef) =>
      this(fallbackModelRef: fallbackModelRef);

  @override
  ModelProfile defaultReasoningEffort(
    ModelReasoningEffort defaultReasoningEffort,
  ) => this(defaultReasoningEffort: defaultReasoningEffort);

  @override
  ModelProfile isDefault(bool isDefault) => this(isDefault: isDefault);

  @override
  ModelProfile lockedByOrg(bool lockedByOrg) => this(lockedByOrg: lockedByOrg);

  @override
  ModelProfile version(int version) => this(version: version);

  @override
  ModelProfile createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  ModelProfile updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ModelProfile(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ModelProfile(...).copyWith(id: 12, name: "My name")
  /// ````
  ModelProfile call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? ownerUserId = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? instructions = const $CopyWithPlaceholder(),
    Object? fallbackModelRef = const $CopyWithPlaceholder(),
    Object? defaultReasoningEffort = const $CopyWithPlaceholder(),
    Object? isDefault = const $CopyWithPlaceholder(),
    Object? lockedByOrg = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return ModelProfile(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as ModelProfileScope,
      ownerUserId: ownerUserId == const $CopyWithPlaceholder()
          ? _value.ownerUserId
          // ignore: cast_nullable_to_non_nullable
          : ownerUserId as String?,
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
          : defaultReasoningEffort as ModelReasoningEffort,
      isDefault: isDefault == const $CopyWithPlaceholder()
          ? _value.isDefault
          // ignore: cast_nullable_to_non_nullable
          : isDefault as bool,
      lockedByOrg: lockedByOrg == const $CopyWithPlaceholder()
          ? _value.lockedByOrg
          // ignore: cast_nullable_to_non_nullable
          : lockedByOrg as bool,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $ModelProfileCopyWith on ModelProfile {
  /// Returns a callable class that can be used as follows: `instanceOfModelProfile.copyWith(...)` or like so:`instanceOfModelProfile.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ModelProfileCWProxy get copyWith => _$ModelProfileCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ModelProfile _$ModelProfileFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ModelProfile',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'scope',
            'slug',
            'name',
            'instructions',
            'fallback_model_ref',
            'default_reasoning_effort',
            'is_default',
            'locked_by_org',
            'version',
            'created_at',
            'updated_at',
          ],
        );
        final val = ModelProfile(
          id: $checkedConvert('id', (v) => v as String),
          scope: $checkedConvert(
            'scope',
            (v) => $enumDecode(_$ModelProfileScopeEnumMap, v),
          ),
          ownerUserId: $checkedConvert('owner_user_id', (v) => v as String?),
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
            (v) => $enumDecode(_$ModelReasoningEffortEnumMap, v),
          ),
          isDefault: $checkedConvert('is_default', (v) => v as bool),
          lockedByOrg: $checkedConvert('locked_by_org', (v) => v as bool),
          version: $checkedConvert('version', (v) => (v as num).toInt()),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'ownerUserId': 'owner_user_id',
        'botId': 'bot_id',
        'fallbackModelRef': 'fallback_model_ref',
        'defaultReasoningEffort': 'default_reasoning_effort',
        'isDefault': 'is_default',
        'lockedByOrg': 'locked_by_org',
        'createdAt': 'created_at',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$ModelProfileToJson(ModelProfile instance) =>
    <String, dynamic>{
      'id': instance.id,
      'scope': _$ModelProfileScopeEnumMap[instance.scope]!,
      'owner_user_id': ?instance.ownerUserId,
      'bot_id': ?instance.botId,
      'slug': instance.slug,
      'name': instance.name,
      'description': ?instance.description,
      'instructions': instance.instructions,
      'fallback_model_ref': instance.fallbackModelRef,
      'default_reasoning_effort':
          _$ModelReasoningEffortEnumMap[instance.defaultReasoningEffort]!,
      'is_default': instance.isDefault,
      'locked_by_org': instance.lockedByOrg,
      'version': instance.version,
      'created_at': instance.createdAt.toIso8601String(),
      'updated_at': instance.updatedAt.toIso8601String(),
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
