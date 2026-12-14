// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_org_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOrgUpdateRequestCWProxy {
  PlatformOrgUpdateRequest name(String? name);

  PlatformOrgUpdateRequest slug(String? slug);

  PlatformOrgUpdateRequest planId(String? planId);

  PlatformOrgUpdateRequest kind(PlatformOrgUpdateRequestKindEnum? kind);

  PlatformOrgUpdateRequest cloudInferenceEnabled(bool? cloudInferenceEnabled);

  PlatformOrgUpdateRequest allowPersonalByok(bool? allowPersonalByok);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrgUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrgUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrgUpdateRequest call({
    String? name,
    String? slug,
    String? planId,
    PlatformOrgUpdateRequestKindEnum? kind,
    bool? cloudInferenceEnabled,
    bool? allowPersonalByok,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOrgUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOrgUpdateRequest.copyWith.fieldName(...)`
class _$PlatformOrgUpdateRequestCWProxyImpl
    implements _$PlatformOrgUpdateRequestCWProxy {
  const _$PlatformOrgUpdateRequestCWProxyImpl(this._value);

  final PlatformOrgUpdateRequest _value;

  @override
  PlatformOrgUpdateRequest name(String? name) => this(name: name);

  @override
  PlatformOrgUpdateRequest slug(String? slug) => this(slug: slug);

  @override
  PlatformOrgUpdateRequest planId(String? planId) => this(planId: planId);

  @override
  PlatformOrgUpdateRequest kind(PlatformOrgUpdateRequestKindEnum? kind) =>
      this(kind: kind);

  @override
  PlatformOrgUpdateRequest cloudInferenceEnabled(bool? cloudInferenceEnabled) =>
      this(cloudInferenceEnabled: cloudInferenceEnabled);

  @override
  PlatformOrgUpdateRequest allowPersonalByok(bool? allowPersonalByok) =>
      this(allowPersonalByok: allowPersonalByok);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOrgUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOrgUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOrgUpdateRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? slug = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? cloudInferenceEnabled = const $CopyWithPlaceholder(),
    Object? allowPersonalByok = const $CopyWithPlaceholder(),
  }) {
    return PlatformOrgUpdateRequest(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String?,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as PlatformOrgUpdateRequestKindEnum?,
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

extension $PlatformOrgUpdateRequestCopyWith on PlatformOrgUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOrgUpdateRequest.copyWith(...)` or like so:`instanceOfPlatformOrgUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOrgUpdateRequestCWProxy get copyWith =>
      _$PlatformOrgUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOrgUpdateRequest _$PlatformOrgUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformOrgUpdateRequest',
  json,
  ($checkedConvert) {
    final val = PlatformOrgUpdateRequest(
      name: $checkedConvert('name', (v) => v as String?),
      slug: $checkedConvert('slug', (v) => v as String?),
      planId: $checkedConvert('plan_id', (v) => v as String?),
      kind: $checkedConvert(
        'kind',
        (v) =>
            $enumDecodeNullable(_$PlatformOrgUpdateRequestKindEnumEnumMap, v),
      ),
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
    'cloudInferenceEnabled': 'cloud_inference_enabled',
    'allowPersonalByok': 'allow_personal_byok',
  },
);

Map<String, dynamic> _$PlatformOrgUpdateRequestToJson(
  PlatformOrgUpdateRequest instance,
) => <String, dynamic>{
  'name': ?instance.name,
  'slug': ?instance.slug,
  'plan_id': ?instance.planId,
  'kind': ?_$PlatformOrgUpdateRequestKindEnumEnumMap[instance.kind],
  'cloud_inference_enabled': ?instance.cloudInferenceEnabled,
  'allow_personal_byok': ?instance.allowPersonalByok,
};

const _$PlatformOrgUpdateRequestKindEnumEnumMap = {
  PlatformOrgUpdateRequestKindEnum.org: 'org',
  PlatformOrgUpdateRequestKindEnum.personal: 'personal',
};
