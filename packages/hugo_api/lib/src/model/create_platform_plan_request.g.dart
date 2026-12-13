// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_platform_plan_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreatePlatformPlanRequestCWProxy {
  CreatePlatformPlanRequest slug(String slug);

  CreatePlatformPlanRequest displayName(String displayName);

  CreatePlatformPlanRequest description(String? description);

  CreatePlatformPlanRequest kind(PlatformPlanKind kind);

  CreatePlatformPlanRequest tier(String? tier);

  CreatePlatformPlanRequest priceCents(int? priceCents);

  CreatePlatformPlanRequest currency(String? currency);

  CreatePlatformPlanRequest billingInterval(
    PlatformPlanBillingInterval? billingInterval,
  );

  CreatePlatformPlanRequest status(PlatformPlanStatus? status);

  CreatePlatformPlanRequest isDefault(bool? isDefault);

  CreatePlatformPlanRequest isPublic(bool? isPublic);

  CreatePlatformPlanRequest quotas(PlatformPlanQuotas quotas);

  CreatePlatformPlanRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreatePlatformPlanRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreatePlatformPlanRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreatePlatformPlanRequest call({
    String slug,
    String displayName,
    String? description,
    PlatformPlanKind kind,
    String? tier,
    int? priceCents,
    String? currency,
    PlatformPlanBillingInterval? billingInterval,
    PlatformPlanStatus? status,
    bool? isDefault,
    bool? isPublic,
    PlatformPlanQuotas quotas,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreatePlatformPlanRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreatePlatformPlanRequest.copyWith.fieldName(...)`
class _$CreatePlatformPlanRequestCWProxyImpl
    implements _$CreatePlatformPlanRequestCWProxy {
  const _$CreatePlatformPlanRequestCWProxyImpl(this._value);

  final CreatePlatformPlanRequest _value;

  @override
  CreatePlatformPlanRequest slug(String slug) => this(slug: slug);

  @override
  CreatePlatformPlanRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  CreatePlatformPlanRequest description(String? description) =>
      this(description: description);

  @override
  CreatePlatformPlanRequest kind(PlatformPlanKind kind) => this(kind: kind);

  @override
  CreatePlatformPlanRequest tier(String? tier) => this(tier: tier);

  @override
  CreatePlatformPlanRequest priceCents(int? priceCents) =>
      this(priceCents: priceCents);

  @override
  CreatePlatformPlanRequest currency(String? currency) =>
      this(currency: currency);

  @override
  CreatePlatformPlanRequest billingInterval(
    PlatformPlanBillingInterval? billingInterval,
  ) => this(billingInterval: billingInterval);

  @override
  CreatePlatformPlanRequest status(PlatformPlanStatus? status) =>
      this(status: status);

  @override
  CreatePlatformPlanRequest isDefault(bool? isDefault) =>
      this(isDefault: isDefault);

  @override
  CreatePlatformPlanRequest isPublic(bool? isPublic) =>
      this(isPublic: isPublic);

  @override
  CreatePlatformPlanRequest quotas(PlatformPlanQuotas quotas) =>
      this(quotas: quotas);

  @override
  CreatePlatformPlanRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreatePlatformPlanRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreatePlatformPlanRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreatePlatformPlanRequest call({
    Object? slug = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? tier = const $CopyWithPlaceholder(),
    Object? priceCents = const $CopyWithPlaceholder(),
    Object? currency = const $CopyWithPlaceholder(),
    Object? billingInterval = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? isDefault = const $CopyWithPlaceholder(),
    Object? isPublic = const $CopyWithPlaceholder(),
    Object? quotas = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return CreatePlatformPlanRequest(
      slug: slug == const $CopyWithPlaceholder()
          ? _value.slug
          // ignore: cast_nullable_to_non_nullable
          : slug as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as PlatformPlanKind,
      tier: tier == const $CopyWithPlaceholder()
          ? _value.tier
          // ignore: cast_nullable_to_non_nullable
          : tier as String?,
      priceCents: priceCents == const $CopyWithPlaceholder()
          ? _value.priceCents
          // ignore: cast_nullable_to_non_nullable
          : priceCents as int?,
      currency: currency == const $CopyWithPlaceholder()
          ? _value.currency
          // ignore: cast_nullable_to_non_nullable
          : currency as String?,
      billingInterval: billingInterval == const $CopyWithPlaceholder()
          ? _value.billingInterval
          // ignore: cast_nullable_to_non_nullable
          : billingInterval as PlatformPlanBillingInterval?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PlatformPlanStatus?,
      isDefault: isDefault == const $CopyWithPlaceholder()
          ? _value.isDefault
          // ignore: cast_nullable_to_non_nullable
          : isDefault as bool?,
      isPublic: isPublic == const $CopyWithPlaceholder()
          ? _value.isPublic
          // ignore: cast_nullable_to_non_nullable
          : isPublic as bool?,
      quotas: quotas == const $CopyWithPlaceholder()
          ? _value.quotas
          // ignore: cast_nullable_to_non_nullable
          : quotas as PlatformPlanQuotas,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $CreatePlatformPlanRequestCopyWith on CreatePlatformPlanRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreatePlatformPlanRequest.copyWith(...)` or like so:`instanceOfCreatePlatformPlanRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreatePlatformPlanRequestCWProxy get copyWith =>
      _$CreatePlatformPlanRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreatePlatformPlanRequest _$CreatePlatformPlanRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreatePlatformPlanRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['slug', 'display_name', 'kind', 'quotas'],
    );
    final val = CreatePlatformPlanRequest(
      slug: $checkedConvert('slug', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      description: $checkedConvert('description', (v) => v as String?),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$PlatformPlanKindEnumMap, v),
      ),
      tier: $checkedConvert('tier', (v) => v as String?),
      priceCents: $checkedConvert('price_cents', (v) => (v as num?)?.toInt()),
      currency: $checkedConvert('currency', (v) => v as String?),
      billingInterval: $checkedConvert(
        'billing_interval',
        (v) => $enumDecodeNullable(_$PlatformPlanBillingIntervalEnumMap, v),
      ),
      status: $checkedConvert(
        'status',
        (v) => $enumDecodeNullable(_$PlatformPlanStatusEnumMap, v),
      ),
      isDefault: $checkedConvert('is_default', (v) => v as bool?),
      isPublic: $checkedConvert('is_public', (v) => v as bool?),
      quotas: $checkedConvert(
        'quotas',
        (v) => PlatformPlanQuotas.fromJson(v as Map<String, dynamic>),
      ),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'displayName': 'display_name',
    'priceCents': 'price_cents',
    'billingInterval': 'billing_interval',
    'isDefault': 'is_default',
    'isPublic': 'is_public',
  },
);

Map<String, dynamic> _$CreatePlatformPlanRequestToJson(
  CreatePlatformPlanRequest instance,
) => <String, dynamic>{
  'slug': instance.slug,
  'display_name': instance.displayName,
  'description': ?instance.description,
  'kind': _$PlatformPlanKindEnumMap[instance.kind]!,
  'tier': ?instance.tier,
  'price_cents': ?instance.priceCents,
  'currency': ?instance.currency,
  'billing_interval':
      ?_$PlatformPlanBillingIntervalEnumMap[instance.billingInterval],
  'status': ?_$PlatformPlanStatusEnumMap[instance.status],
  'is_default': ?instance.isDefault,
  'is_public': ?instance.isPublic,
  'quotas': instance.quotas.toJson(),
  'reason': ?instance.reason,
};

const _$PlatformPlanKindEnumMap = {
  PlatformPlanKind.personal: 'personal',
  PlatformPlanKind.org: 'org',
};

const _$PlatformPlanBillingIntervalEnumMap = {
  PlatformPlanBillingInterval.month: 'month',
  PlatformPlanBillingInterval.year: 'year',
  PlatformPlanBillingInterval.custom: 'custom',
};

const _$PlatformPlanStatusEnumMap = {
  PlatformPlanStatus.active: 'active',
  PlatformPlanStatus.archived: 'archived',
};
