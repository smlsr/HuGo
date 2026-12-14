// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_org_create_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOrgCreateRequestCWProxy {
  PlatformOrgCreateRequest name(String name);

  PlatformOrgCreateRequest slug(String slug);

  PlatformOrgCreateRequest planId(String? planId);

  PlatformOrgCreateRequest kind(PlatformOrgCreateRequestKindEnum? kind);

  PlatformOrgCreateRequest ownerEmail(String? ownerEmail);

  PlatformOrgCreateRequest ownerUserId(String? ownerUserId);

  PlatformOrgCreateRequest cloudInferenceEnabled(bool? cloudInferenceEnabled);

  PlatformOrgCreateRequest allowPersonalByok(bool? allowPersonalByok);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrgCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrgCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrgCreateRequest call({
    String name,
    String slug,
    String? planId,
    PlatformOrgCreateRequestKindEnum? kind,
    String? ownerEmail,
    String? ownerUserId,
    bool? cloudInferenceEnabled,
    bool? allowPersonalByok,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOrgCreateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOrgCreateRequest.copyWith.fieldName(...)`
class _$PlatformOrgCreateRequestCWProxyImpl
    implements _$PlatformOrgCreateRequestCWProxy {
  const _$PlatformOrgCreateRequestCWProxyImpl(this._value);

  final PlatformOrgCreateRequest _value;

  @override
  PlatformOrgCreateRequest name(String name) => this(name: name);

  @override
  PlatformOrgCreateRequest slug(String slug) => this(slug: slug);

  @override
  PlatformOrgCreateRequest planId(String? planId) => this(planId: planId);

  @override
  PlatformOrgCreateRequest kind(PlatformOrgCreateRequestKindEnum? kind) =>
      this(kind: kind);

  @override
  PlatformOrgCreateRequest ownerEmail(String? ownerEmail) =>
      this(ownerEmail: ownerEmail);

  @override
  PlatformOrgCreateRequest ownerUserId(String? ownerUserId) =>
      this(ownerUserId: ownerUserId);

  @override
  PlatformOrgCreateRequest cloudInferenceEnabled(bool? cloudInferenceEnabled) =>
      this(cloudInferenceEnabled: cloudInferenceEnabled);

  @override
  PlatformOrgCreateRequest allowPersonalByok(bool? allowPersonalByok) =>
      this(allowPersonalByok: allowPersonalByok);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrgCreateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrgCreateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrgCreateRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? ownerEmail = const $CopyWithPlaceholder(),
    Object? ownerUserId = const $CopyWithPlaceholder(),
    Object? cloudInferenceEnabled = const $CopyWithPlaceholder(),
    Object? allowPersonalByok = const $CopyWithPlaceholder(),
  }) {
    return PlatformOrgCreateRequest(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as PlatformOrgCreateRequestKindEnum?,
      ownerEmail: ownerEmail == const $CopyWithPlaceholder()
          ? _value.ownerEmail
          // ignore: cast_nullable_to_non_nullable
          : ownerEmail as String?,
      ownerUserId: ownerUserId == const $CopyWithPlaceholder()
          ? _value.ownerUserId
          // ignore: cast_nullable_to_non_nullable
          : ownerUserId as String?,
      cloudInferenceEnabled:
          cloudInferenceEnabled == const $CopyWithPlaceholder()
          ? _value.cloudInferenceEnabled
          // ignore: cast_nullable_to_non_nullable
          : cloudInferenceEnabled as bool?,
      allowPersonalByok: allowPersonalByok == const $CopyWithPlaceholder()
          ? _value.allowPersonalByok
          // ignore: cast_nullable_to_non_nullable
          : allowPersonalByok as bool?,
    );
  }
}

extension $PlatformOrgCreateRequestCopyWith on PlatformOrgCreateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOrgCreateRequest.copyWith(...)` or like so:`instanceOfPlatformOrgCreateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOrgCreateRequestCWProxy get copyWith =>
      _$PlatformOrgCreateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOrgCreateRequest _$PlatformOrgCreateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformOrgCreateRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['name', 'slug']);
    final val = PlatformOrgCreateRequest(
      name: $checkedConvert('name', (v) => v as String),
      slug: $checkedConvert('slug', (v) => v as String),
      planId: $checkedConvert('plan_id', (v) => v as String?),
      kind: $checkedConvert(
        'kind',
        (v) =>
            $enumDecodeNullable(_$PlatformOrgCreateRequestKindEnumEnumMap, v),
      ),
      ownerEmail: $checkedConvert('owner_email', (v) => v as String?),
      ownerUserId: $checkedConvert('owner_user_id', (v) => v as String?),
      cloudInferenceEnabled: $checkedConvert(
        'cloud_inference_enabled',
        (v) => v as bool?,
      ),
      allowPersonalByok: $checkedConvert(
        'allow_personal_byok',
        (v) => v as bool?,
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'planId': 'plan_id',
    'ownerEmail': 'owner_email',
    'ownerUserId': 'owner_user_id',
    'cloudInferenceEnabled': 'cloud_inference_enabled',
    'allowPersonalByok': 'allow_personal_byok',
  },
);

Map<String, dynamic> _$PlatformOrgCreateRequestToJson(
  PlatformOrgCreateRequest instance,
) => <String, dynamic>{
  'name': instance.name,
  'slug': instance.slug,
  'plan_id': ?instance.planId,
  'kind': ?_$PlatformOrgCreateRequestKindEnumEnumMap[instance.kind],
  'owner_email': ?instance.ownerEmail,
  'owner_user_id': ?instance.ownerUserId,
  'cloud_inference_enabled': ?instance.cloudInferenceEnabled,
  'allow_personal_byok': ?instance.allowPersonalByok,
};

const _$PlatformOrgCreateRequestKindEnumEnumMap = {
  PlatformOrgCreateRequestKindEnum.org: 'org',
  PlatformOrgCreateRequestKindEnum.personal: 'personal',
};
