// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_override_revision.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptOverrideRevisionCWProxy {
  PromptOverrideRevision id(String id);

  PromptOverrideRevision overrideId(String overrideId);

  PromptOverrideRevision version(int version);

  PromptOverrideRevision mode(PromptMergeMode? mode);

  PromptOverrideRevision status(PromptOverrideStatus? status);

  PromptOverrideRevision template(String? template);

  PromptOverrideRevision checksum(String? checksum);

  PromptOverrideRevision actor(String? actor);

  PromptOverrideRevision createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideRevision(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideRevision(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideRevision call({
    String id,
    String overrideId,
    int version,
    PromptMergeMode? mode,
    PromptOverrideStatus? status,
    String? template,
    String? checksum,
    String? actor,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptOverrideRevision.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptOverrideRevision.copyWith.fieldName(...)`
class _$PromptOverrideRevisionCWProxyImpl
    implements _$PromptOverrideRevisionCWProxy {
  const _$PromptOverrideRevisionCWProxyImpl(this._value);

  final PromptOverrideRevision _value;

  @override
  PromptOverrideRevision id(String id) => this(id: id);

  @override
  PromptOverrideRevision overrideId(String overrideId) =>
      this(overrideId: overrideId);

  @override
  PromptOverrideRevision version(int version) => this(version: version);

  @override
  PromptOverrideRevision mode(PromptMergeMode? mode) => this(mode: mode);

  @override
  PromptOverrideRevision status(PromptOverrideStatus? status) =>
      this(status: status);

  @override
  PromptOverrideRevision template(String? template) => this(template: template);

  @override
  PromptOverrideRevision checksum(String? checksum) => this(checksum: checksum);

  @override
  PromptOverrideRevision actor(String? actor) => this(actor: actor);

  @override
  PromptOverrideRevision createdAt(DateTime? createdAt) =>
      this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptOverrideRevision(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptOverrideRevision(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptOverrideRevision call({
    Object? id = const $CopyWithPlaceholder(),
    Object? overrideId = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? template = const $CopyWithPlaceholder(),
    Object? checksum = const $CopyWithPlaceholder(),
    Object? actor = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return PromptOverrideRevision(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      overrideId: overrideId == const $CopyWithPlaceholder()
          ? _value.overrideId
          // ignore: cast_nullable_to_non_nullable
          : overrideId as String,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as PromptMergeMode?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PromptOverrideStatus?,
      template: template == const $CopyWithPlaceholder()
          ? _value.template
          // ignore: cast_nullable_to_non_nullable
          : template as String?,
      checksum: checksum == const $CopyWithPlaceholder()
          ? _value.checksum
          // ignore: cast_nullable_to_non_nullable
          : checksum as String?,
      actor: actor == const $CopyWithPlaceholder()
          ? _value.actor
          // ignore: cast_nullable_to_non_nullable
          : actor as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $PromptOverrideRevisionCopyWith on PromptOverrideRevision {
  /// Returns a callable class that can be used as follows: `instanceOfPromptOverrideRevision.copyWith(...)` or like so:`instanceOfPromptOverrideRevision.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptOverrideRevisionCWProxy get copyWith =>
      _$PromptOverrideRevisionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptOverrideRevision _$PromptOverrideRevisionFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PromptOverrideRevision',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['id', 'override_id', 'version']);
    final val = PromptOverrideRevision(
      id: $checkedConvert('id', (v) => v as String),
      overrideId: $checkedConvert('override_id', (v) => v as String),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecodeNullable(_$PromptMergeModeEnumMap, v),
      ),
      status: $checkedConvert(
        'status',
        (v) => $enumDecodeNullable(_$PromptOverrideStatusEnumMap, v),
      ),
      template: $checkedConvert('template', (v) => v as String?),
      checksum: $checkedConvert('checksum', (v) => v as String?),
      actor: $checkedConvert('actor', (v) => v as String?),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'overrideId': 'override_id', 'createdAt': 'created_at'},
);

Map<String, dynamic> _$PromptOverrideRevisionToJson(
  PromptOverrideRevision instance,
) => <String, dynamic>{
  'id': instance.id,
  'override_id': instance.overrideId,
  'version': instance.version,
  'mode': ?_$PromptMergeModeEnumMap[instance.mode],
  'status': ?_$PromptOverrideStatusEnumMap[instance.status],
  'template': ?instance.template,
  'checksum': ?instance.checksum,
  'actor': ?instance.actor,
  'created_at': ?instance.createdAt?.toIso8601String(),
};

const _$PromptMergeModeEnumMap = {
  PromptMergeMode.replace: 'replace',
  PromptMergeMode.append: 'append',
  PromptMergeMode.prepend: 'prepend',
  PromptMergeMode.disable: 'disable',
};

const _$PromptOverrideStatusEnumMap = {
  PromptOverrideStatus.draft: 'draft',
  PromptOverrideStatus.active: 'active',
  PromptOverrideStatus.archived: 'archived',
};
