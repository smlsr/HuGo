// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'entitlement_usage_trend_point.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EntitlementUsageTrendPointCWProxy {
  EntitlementUsageTrendPoint date(String date);

  EntitlementUsageTrendPoint tokens(int tokens);

  EntitlementUsageTrendPoint costCents(int costCents);

  EntitlementUsageTrendPoint runs(int runs);

  EntitlementUsageTrendPoint activeMembers(int activeMembers);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementUsageTrendPoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementUsageTrendPoint(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementUsageTrendPoint call({
    String date,
    int tokens,
    int costCents,
    int runs,
    int activeMembers,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEntitlementUsageTrendPoint.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEntitlementUsageTrendPoint.copyWith.fieldName(...)`
class _$EntitlementUsageTrendPointCWProxyImpl
    implements _$EntitlementUsageTrendPointCWProxy {
  const _$EntitlementUsageTrendPointCWProxyImpl(this._value);

  final EntitlementUsageTrendPoint _value;

  @override
  EntitlementUsageTrendPoint date(String date) => this(date: date);

  @override
  EntitlementUsageTrendPoint tokens(int tokens) => this(tokens: tokens);

  @override
  EntitlementUsageTrendPoint costCents(int costCents) =>
      this(costCents: costCents);

  @override
  EntitlementUsageTrendPoint runs(int runs) => this(runs: runs);

  @override
  EntitlementUsageTrendPoint activeMembers(int activeMembers) =>
      this(activeMembers: activeMembers);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementUsageTrendPoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementUsageTrendPoint(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementUsageTrendPoint call({
    Object? date = const $CopyWithPlaceholder(),
    Object? tokens = const $CopyWithPlaceholder(),
    Object? costCents = const $CopyWithPlaceholder(),
    Object? runs = const $CopyWithPlaceholder(),
    Object? activeMembers = const $CopyWithPlaceholder(),
  }) {
    return EntitlementUsageTrendPoint(
      date: date == const $CopyWithPlaceholder()
          ? _value.date
          // ignore: cast_nullable_to_non_nullable
          : date as String,
      tokens: tokens == const $CopyWithPlaceholder()
          ? _value.tokens
          // ignore: cast_nullable_to_non_nullable
          : tokens as int,
      costCents: costCents == const $CopyWithPlaceholder()
          ? _value.costCents
          // ignore: cast_nullable_to_non_nullable
          : costCents as int,
      runs: runs == const $CopyWithPlaceholder()
          ? _value.runs
          // ignore: cast_nullable_to_non_nullable
          : runs as int,
      activeMembers: activeMembers == const $CopyWithPlaceholder()
          ? _value.activeMembers
          // ignore: cast_nullable_to_non_nullable
          : activeMembers as int,
    );
  }
}

extension $EntitlementUsageTrendPointCopyWith on EntitlementUsageTrendPoint {
  /// Returns a callable class that can be used as follows: `instanceOfEntitlementUsageTrendPoint.copyWith(...)` or like so:`instanceOfEntitlementUsageTrendPoint.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EntitlementUsageTrendPointCWProxy get copyWith =>
      _$EntitlementUsageTrendPointCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EntitlementUsageTrendPoint _$EntitlementUsageTrendPointFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EntitlementUsageTrendPoint',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'date',
        'tokens',
        'cost_cents',
        'runs',
        'active_members',
      ],
    );
    final val = EntitlementUsageTrendPoint(
      date: $checkedConvert('date', (v) => v as String),
      tokens: $checkedConvert('tokens', (v) => (v as num).toInt()),
      costCents: $checkedConvert('cost_cents', (v) => (v as num).toInt()),
      runs: $checkedConvert('runs', (v) => (v as num).toInt()),
      activeMembers: $checkedConvert(
        'active_members',
        (v) => (v as num).toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'costCents': 'cost_cents',
    'activeMembers': 'active_members',
  },
);

Map<String, dynamic> _$EntitlementUsageTrendPointToJson(
  EntitlementUsageTrendPoint instance,
) => <String, dynamic>{
  'date': instance.date,
  'tokens': instance.tokens,
  'cost_cents': instance.costCents,
  'runs': instance.runs,
  'active_members': instance.activeMembers,
};
