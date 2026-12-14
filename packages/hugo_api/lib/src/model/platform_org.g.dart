// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_org.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOrgCWProxy {
  PlatformOrg id(String id);

  PlatformOrg name(String name);

  PlatformOrg slug(String slug);

  PlatformOrg kind(PlatformOrgKindEnum kind);

  PlatformOrg planId(String planId);

  PlatformOrg memberCount(int memberCount);

  PlatformOrg botCount(int botCount);

  PlatformOrg ruleCount(int ruleCount);

  PlatformOrg cloudInferenceEnabled(bool? cloudInferenceEnabled);

  PlatformOrg allowPersonalByok(bool? allowPersonalByok);

  PlatformOrg planName(String? planName);

  PlatformOrg maxSeats(int? maxSeats);

  PlatformOrg createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrg(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrg(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrg call({
    String id,
    String name,
    String slug,
    PlatformOrgKindEnum kind,
    String planId,
    int memberCount,
    int botCount,
    int ruleCount,
    bool? cloudInferenceEnabled,
    bool? allowPersonalByok,
    String? planName,
    int? maxSeats,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOrg.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOrg.copyWith.fieldName(...)`
class _$PlatformOrgCWProxyImpl implements _$PlatformOrgCWProxy {
  const _$PlatformOrgCWProxyImpl(this._value);

  final PlatformOrg _value;

  @override
  PlatformOrg id(String id) => this(id: id);

  @override
  PlatformOrg name(String name) => this(name: name);

  @override
  PlatformOrg slug(String slug) => this(slug: slug);

  @override
  PlatformOrg kind(PlatformOrgKindEnum kind) => this(kind: kind);

  @override
  PlatformOrg planId(String planId) => this(planId: planId);

  @override
  PlatformOrg memberCount(int memberCount) => this(memberCount: memberCount);

  @override
  PlatformOrg botCount(int botCount) => this(botCount: botCount);

  @override
  PlatformOrg ruleCount(int ruleCount) => this(ruleCount: ruleCount);

  @override
  PlatformOrg cloudInferenceEnabled(bool? cloudInferenceEnabled) =>
      this(cloudInferenceEnabled: cloudInferenceEnabled);

  @override
  PlatformOrg allowPersonalByok(bool? allowPersonalByok) =>
      this(allowPersonalByok: allowPersonalByok);

  @override
  PlatformOrg planName(String? planName) => this(planName: planName);

  @override
  PlatformOrg maxSeats(int? maxSeats) => this(maxSeats: maxSeats);

  @override
  PlatformOrg createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrg(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrg(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrg call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
    Object? memberCount = const $CopyWithPlaceholder(),
    Object? botCount = const $CopyWithPlaceholder(),
    Object? ruleCount = const $CopyWithPlaceholder(),
    Object? cloudInferenceEnabled = const $CopyWithPlaceholder(),
    Object? allowPersonalByok = const $CopyWithPlaceholder(),
    Object? planName = const $CopyWithPlaceholder(),
    Object? maxSeats = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return PlatformOrg(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as PlatformOrgKindEnum,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String,
      memberCount: memberCount == const $CopyWithPlaceholder()
          ? _value.memberCount
          // ignore: cast_nullable_to_non_nullable
          : memberCount as int,
      botCount: botCount == const $CopyWithPlaceholder()
          ? _value.botCount
          // ignore: cast_nullable_to_non_nullable
          : botCount as int,
      ruleCount: ruleCount == const $CopyWithPlaceholder()
          ? _value.ruleCount
          // ignore: cast_nullable_to_non_nullable
          : ruleCount as int,
      cloudInferenceEnabled:
          cloudInferenceEnabled == const $CopyWithPlaceholder()
          ? _value.cloudInferenceEnabled
          // ignore: cast_nullable_to_non_nullable
          : cloudInferenceEnabled as bool?,
      allowPersonalByok: allowPersonalByok == const $CopyWithPlaceholder()
          ? _value.allowPersonalByok
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalByok as bool?,
      planName: planName == const $CopyWithPlaceholder()
          ? _value.planName
          // ignore: cast_nullable_to_non_nullable
          : planName as String?,
      maxSeats: maxSeats == const $CopyWithPlaceholder()
          ? _value.maxSeats
          // ignore: cast_nullable_to_non_nullable
          : maxSeats as int?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $PlatformOrgCopyWith on PlatformOrg {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOrg.copyWith(...)` or like so:`instanceOfPlatformOrg.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOrgCWProxy get copyWith => _$PlatformOrgCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOrg _$PlatformOrgFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PlatformOrg',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'name',
        'slug',
        'kind',
        'plan_id',
        'member_count',
        'bot_count',
        'rule_count',
        'created_at',
      ],
    );
    final val = PlatformOrg(
      id: $checkedConvert('id', (v) => v as String),
      name: $checkedConvert('name', (v) => v as String),
      slug: $checkedConvert('slug', (v) => v as String),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$PlatformOrgKindEnumEnumMap, v),
      ),
      planId: $checkedConvert('plan_id', (v) => v as String),
      memberCount: $checkedConvert('member_count', (v) => (v as num).toInt()),
      botCount: $checkedConvert('bot_count', (v) => (v as num).toInt()),
      ruleCount: $checkedConvert('rule_count', (v) => (v as num).toInt()),
      cloudInferenceEnabled: $checkedConvert(
        'cloud_inference_enabled',
        (v) => v as bool?,
      ),
      allowPersonalByok: $checkedConvert(
        'allow_personal_byok',
        (v) => v as bool?,
      ),
      planName: $checkedConvert('plan_name', (v) => v as String?),
      maxSeats: $checkedConvert('max_seats', (v) => (v as num?)?.toInt()),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'planId': 'plan_id',
    'memberCount': 'member_count',
    'botCount': 'bot_count',
    'ruleCount': 'rule_count',
    'cloudInferenceEnabled': 'cloud_inference_enabled',
    'allowPersonalByok': 'allow_personal_byok',
    'planName': 'plan_name',
    'maxSeats': 'max_seats',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$PlatformOrgToJson(PlatformOrg instance) =>
    <String, dynamic>{
      'id': instance.id,
      'name': instance.name,
      'slug': instance.slug,
      'kind': _$PlatformOrgKindEnumEnumMap[instance.kind]!,
      'plan_id': instance.planId,
      'member_count': instance.memberCount,
      'bot_count': instance.botCount,
      'rule_count': instance.ruleCount,
      'cloud_inference_enabled': ?instance.cloudInferenceEnabled,
      'allow_personal_byok': ?instance.allowPersonalByok,
      'plan_name': ?instance.planName,
      'max_seats': ?instance.maxSeats,
      'created_at': instance.createdAt.toIso8601String(),
    };

const _$PlatformOrgKindEnumEnumMap = {
  PlatformOrgKindEnum.personal: 'personal',
  PlatformOrgKindEnum.org: 'org',
};
