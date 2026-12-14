// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'entitlements.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EntitlementsCWProxy {
  Entitlements accountId(String accountId);

  Entitlements planId(String planId);

  Entitlements planName(String planName);

  Entitlements limits(EntitlementLimits limits);

  Entitlements planDefaults(EntitlementLimits planDefaults);

  Entitlements usage(EntitlementUsage usage);

  Entitlements overrides(List<EntitlementOverrideEntry> overrides);

  Entitlements memberAllocations(List<MemberAllocation> memberAllocations);

  Entitlements priceMonthlyCents(int? priceMonthlyCents);

  Entitlements currency(String? currency);

  Entitlements perMemberLimits(PerMemberLimits? perMemberLimits);

  Entitlements aggregateTeamLimits(AggregateTeamLimits? aggregateTeamLimits);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Entitlements(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Entitlements(...).copyWith(id: 12, name: "My name")
  /// ````
  Entitlements call({
    String accountId,
    String planId,
    String planName,
    EntitlementLimits limits,
    EntitlementLimits planDefaults,
    EntitlementUsage usage,
    List<EntitlementOverrideEntry> overrides,
    List<MemberAllocation> memberAllocations,
    int? priceMonthlyCents,
    String? currency,
    PerMemberLimits? perMemberLimits,
    AggregateTeamLimits? aggregateTeamLimits,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEntitlements.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEntitlements.copyWith.fieldName(...)`
class _$EntitlementsCWProxyImpl implements _$EntitlementsCWProxy {
  const _$EntitlementsCWProxyImpl(this._value);

  final Entitlements _value;

  @override
  Entitlements accountId(String accountId) => this(accountId: accountId);

  @override
  Entitlements planId(String planId) => this(planId: planId);

  @override
  Entitlements planName(String planName) => this(planName: planName);

  @override
  Entitlements limits(EntitlementLimits limits) => this(limits: limits);

  @override
  Entitlements planDefaults(EntitlementLimits planDefaults) =>
      this(planDefaults: planDefaults);

  @override
  Entitlements usage(EntitlementUsage usage) => this(usage: usage);

  @override
  Entitlements overrides(List<EntitlementOverrideEntry> overrides) =>
      this(overrides: overrides);

  @override
  Entitlements memberAllocations(List<MemberAllocation> memberAllocations) =>
      this(memberAllocations: memberAllocations);

  @override
  Entitlements priceMonthlyCents(int? priceMonthlyCents) =>
      this(priceMonthlyCents: priceMonthlyCents);

  @override
  Entitlements currency(String? currency) => this(currency: currency);

  @override
  Entitlements perMemberLimits(PerMemberLimits? perMemberLimits) =>
      this(perMemberLimits: perMemberLimits);

  @override
  Entitlements aggregateTeamLimits(AggregateTeamLimits? aggregateTeamLimits) =>
      this(aggregateTeamLimits: aggregateTeamLimits);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Entitlements(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Entitlements(...).copyWith(id: 12, name: "My name")
  /// ````
  Entitlements call({
    Object? accountId = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
    Object? planName = const $CopyWithPlaceholder(),
    Object? limits = const $CopyWithPlaceholder(),
    Object? planDefaults = const $CopyWithPlaceholder(),
    Object? usage = const $CopyWithPlaceholder(),
    Object? overrides = const $CopyWithPlaceholder(),
    Object? memberAllocations = const $CopyWithPlaceholder(),
    Object? priceMonthlyCents = const $CopyWithPlaceholder(),
    Object? currency = const $CopyWithPlaceholder(),
    Object? perMemberLimits = const $CopyWithPlaceholder(),
    Object? aggregateTeamLimits = const $CopyWithPlaceholder(),
  }) {
    return Entitlements(
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String,
      planName: planName == const $CopyWithPlaceholder()
          ? _value.planName
          // ignore: cast_nullable_to_non_nullable
          : planName as String,
      limits: limits == const $CopyWithPlaceholder()
          ? _value.limits
          // ignore: cast_nullable_to_non_nullable
          : limits as EntitlementLimits,
      planDefaults: planDefaults == const $CopyWithPlaceholder()
          ? _value.planDefaults
          // ignore: cast_nullable_to_non_nullable
          : planDefaults as EntitlementLimits,
      usage: usage == const $CopyWithPlaceholder()
          ? _value.usage
          // ignore: cast_nullable_to_non_nullable
          : usage as EntitlementUsage,
      overrides: overrides == const $CopyWithPlaceholder()
          ? _value.overrides
          // ignore: cast_nullable_to_non_nullable
          : overrides as List<EntitlementOverrideEntry>,
      memberAllocations: memberAllocations == const $CopyWithPlaceholder()
          ? _value.memberAllocations
          // ignore: cast_nullable_to_non_nullable
          : memberAllocations as List<MemberAllocation>,
      priceMonthlyCents: priceMonthlyCents == const $CopyWithPlaceholder()
          ? _value.priceMonthlyCents
          // ignore: cast_nullable_to_non_nullable
          : priceMonthlyCents as int?,
      currency: currency == const $CopyWithPlaceholder()
          ? _value.currency
          // ignore: cast_nullable_to_non_nullable
          : currency as String?,
      perMemberLimits: perMemberLimits == const $CopyWithPlaceholder()
          ? _value.perMemberLimits
          // ignore: cast_nullable_to_non_nullable
          : perMemberLimits as PerMemberLimits?,
      aggregateTeamLimits: aggregateTeamLimits == const $CopyWithPlaceholder()
          ? _value.aggregateTeamLimits
          // ignore: cast_nullable_to_non_nullable
          : aggregateTeamLimits as AggregateTeamLimits?,
    );
  }
}

extension $EntitlementsCopyWith on Entitlements {
  /// Returns a callable class that can be used as follows: `instanceOfEntitlements.copyWith(...)` or like so:`instanceOfEntitlements.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EntitlementsCWProxy get copyWith => _$EntitlementsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Entitlements _$EntitlementsFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'Entitlements',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'account_id',
        'plan_id',
        'plan_name',
        'limits',
        'plan_defaults',
        'usage',
        'overrides',
        'member_allocations',
      ],
    );
    final val = Entitlements(
      accountId: $checkedConvert('account_id', (v) => v as String),
      planId: $checkedConvert('plan_id', (v) => v as String),
      planName: $checkedConvert('plan_name', (v) => v as String),
      limits: $checkedConvert(
        'limits',
        (v) => EntitlementLimits.fromJson(v as Map<String, dynamic>),
      ),
      planDefaults: $checkedConvert(
        'plan_defaults',
        (v) => EntitlementLimits.fromJson(v as Map<String, dynamic>),
      ),
      usage: $checkedConvert(
        'usage',
        (v) => EntitlementUsage.fromJson(v as Map<String, dynamic>),
      ),
      overrides: $checkedConvert(
        'overrides',
        (v) => (v as List<dynamic>)
            .map(
              (e) =>
                  EntitlementOverrideEntry.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      memberAllocations: $checkedConvert(
        'member_allocations',
        (v) => (v as List<dynamic>)
            .map((e) => MemberAllocation.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      priceMonthlyCents: $checkedConvert(
        'price_monthly_cents',
        (v) => (v as num?)?.toInt(),
      ),
      currency: $checkedConvert('currency', (v) => v as String?),
      perMemberLimits: $checkedConvert(
        'per_member_limits',
        (v) => v == null
            ? null
            : PerMemberLimits.fromJson(v as Map<String, dynamic>),
      ),
      aggregateTeamLimits: $checkedConvert(
        'aggregate_team_limits',
        (v) => v == null
            ? null
            : AggregateTeamLimits.fromJson(v as Map<String, dynamic>),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'planId': 'plan_id',
    'planName': 'plan_name',
    'planDefaults': 'plan_defaults',
    'memberAllocations': 'member_allocations',
    'priceMonthlyCents': 'price_monthly_cents',
    'perMemberLimits': 'per_member_limits',
    'aggregateTeamLimits': 'aggregate_team_limits',
  },
);

Map<String, dynamic> _$EntitlementsToJson(Entitlements instance) =>
    <String, dynamic>{
      'account_id': instance.accountId,
      'plan_id': instance.planId,
      'plan_name': instance.planName,
      'limits': instance.limits.toJson(),
      'plan_defaults': instance.planDefaults.toJson(),
      'usage': instance.usage.toJson(),
      'overrides': instance.overrides.map((e) => e.toJson()).toList(),
      'member_allocations': instance.memberAllocations
          .map((e) => e.toJson())
          .toList(),
      'price_monthly_cents': ?instance.priceMonthlyCents,
      'currency': ?instance.currency,
      'per_member_limits': ?instance.perMemberLimits?.toJson(),
      'aggregate_team_limits': ?instance.aggregateTeamLimits?.toJson(),
    };
