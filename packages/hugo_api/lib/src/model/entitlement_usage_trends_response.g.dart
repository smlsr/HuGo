// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'entitlement_usage_trends_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$EntitlementUsageTrendsResponseCWProxy {
  EntitlementUsageTrendsResponse accountId(String accountId);

  EntitlementUsageTrendsResponse period(String period);

  EntitlementUsageTrendsResponse windowDays(int windowDays);

  EntitlementUsageTrendsResponse currentTokens(int currentTokens);

  EntitlementUsageTrendsResponse previousTokens(int previousTokens);

  EntitlementUsageTrendsResponse tokensTrendPct(double tokensTrendPct);

  EntitlementUsageTrendsResponse currentCostCents(int currentCostCents);

  EntitlementUsageTrendsResponse previousCostCents(int previousCostCents);

  EntitlementUsageTrendsResponse costTrendPct(double costTrendPct);

  EntitlementUsageTrendsResponse currentRuns(int currentRuns);

  EntitlementUsageTrendsResponse previousRuns(int previousRuns);

  EntitlementUsageTrendsResponse runsTrendPct(double runsTrendPct);

  EntitlementUsageTrendsResponse daily(List<EntitlementUsageTrendPoint> daily);

  EntitlementUsageTrendsResponse members(
    List<EntitlementMemberUsageSummary> members,
  );

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementUsageTrendsResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementUsageTrendsResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementUsageTrendsResponse call({
    String accountId,
    String period,
    int windowDays,
    int currentTokens,
    int previousTokens,
    double tokensTrendPct,
    int currentCostCents,
    int previousCostCents,
    double costTrendPct,
    int currentRuns,
    int previousRuns,
    double runsTrendPct,
    List<EntitlementUsageTrendPoint> daily,
    List<EntitlementMemberUsageSummary> members,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfEntitlementUsageTrendsResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfEntitlementUsageTrendsResponse.copyWith.fieldName(...)`
class _$EntitlementUsageTrendsResponseCWProxyImpl
    implements _$EntitlementUsageTrendsResponseCWProxy {
  const _$EntitlementUsageTrendsResponseCWProxyImpl(this._value);

  final EntitlementUsageTrendsResponse _value;

  @override
  EntitlementUsageTrendsResponse accountId(String accountId) =>
      this(accountId: accountId);

  @override
  EntitlementUsageTrendsResponse period(String period) => this(period: period);

  @override
  EntitlementUsageTrendsResponse windowDays(int windowDays) =>
      this(windowDays: windowDays);

  @override
  EntitlementUsageTrendsResponse currentTokens(int currentTokens) =>
      this(currentTokens: currentTokens);

  @override
  EntitlementUsageTrendsResponse previousTokens(int previousTokens) =>
      this(previousTokens: previousTokens);

  @override
  EntitlementUsageTrendsResponse tokensTrendPct(double tokensTrendPct) =>
      this(tokensTrendPct: tokensTrendPct);

  @override
  EntitlementUsageTrendsResponse currentCostCents(int currentCostCents) =>
      this(currentCostCents: currentCostCents);

  @override
  EntitlementUsageTrendsResponse previousCostCents(int previousCostCents) =>
      this(previousCostCents: previousCostCents);

  @override
  EntitlementUsageTrendsResponse costTrendPct(double costTrendPct) =>
      this(costTrendPct: costTrendPct);

  @override
  EntitlementUsageTrendsResponse currentRuns(int currentRuns) =>
      this(currentRuns: currentRuns);

  @override
  EntitlementUsageTrendsResponse previousRuns(int previousRuns) =>
      this(previousRuns: previousRuns);

  @override
  EntitlementUsageTrendsResponse runsTrendPct(double runsTrendPct) =>
      this(runsTrendPct: runsTrendPct);

  @override
  EntitlementUsageTrendsResponse daily(
    List<EntitlementUsageTrendPoint> daily,
  ) => this(daily: daily);

  @override
  EntitlementUsageTrendsResponse members(
    List<EntitlementMemberUsageSummary> members,
  ) => this(members: members);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `EntitlementUsageTrendsResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// EntitlementUsageTrendsResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  EntitlementUsageTrendsResponse call({
    Object? accountId = const $CopyWithPlaceholder(),
    Object? period = const $CopyWithPlaceholder(),
    Object? windowDays = const $CopyWithPlaceholder(),
    Object? currentTokens = const $CopyWithPlaceholder(),
    Object? previousTokens = const $CopyWithPlaceholder(),
    Object? tokensTrendPct = const $CopyWithPlaceholder(),
    Object? currentCostCents = const $CopyWithPlaceholder(),
    Object? previousCostCents = const $CopyWithPlaceholder(),
    Object? costTrendPct = const $CopyWithPlaceholder(),
    Object? currentRuns = const $CopyWithPlaceholder(),
    Object? previousRuns = const $CopyWithPlaceholder(),
    Object? runsTrendPct = const $CopyWithPlaceholder(),
    Object? daily = const $CopyWithPlaceholder(),
    Object? members = const $CopyWithPlaceholder(),
  }) {
    return EntitlementUsageTrendsResponse(
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      period: period == const $CopyWithPlaceholder()
          ? _value.period
          // ignore: cast_nullable_to_non_nullable
          : period as String,
      windowDays: windowDays == const $CopyWithPlaceholder()
          ? _value.windowDays
          // ignore: cast_nullable_to_non_nullable
          : windowDays as int,
      currentTokens: currentTokens == const $CopyWithPlaceholder()
          ? _value.currentTokens
          // ignore: cast_nullable_to_non_nullable
          : currentTokens as int,
      previousTokens: previousTokens == const $CopyWithPlaceholder()
          ? _value.previousTokens
          // ignore: cast_nullable_to_non_nullable
          : previousTokens as int,
      tokensTrendPct: tokensTrendPct == const $CopyWithPlaceholder()
          ? _value.tokensTrendPct
          // ignore: cast_nullable_to_non_nullable
          : tokensTrendPct as double,
      currentCostCents: currentCostCents == const $CopyWithPlaceholder()
          ? _value.currentCostCents
          // ignore: cast_nullable_to_non_nullable
          : currentCostCents as int,
      previousCostCents: previousCostCents == const $CopyWithPlaceholder()
          ? _value.previousCostCents
          // ignore: cast_nullable_to_non_nullable
          : previousCostCents as int,
      costTrendPct: costTrendPct == const $CopyWithPlaceholder()
          ? _value.costTrendPct
          // ignore: cast_nullable_to_non_nullable
          : costTrendPct as double,
      currentRuns: currentRuns == const $CopyWithPlaceholder()
          ? _value.currentRuns
          // ignore: cast_nullable_to_non_nullable
          : currentRuns as int,
      previousRuns: previousRuns == const $CopyWithPlaceholder()
          ? _value.previousRuns
          // ignore: cast_nullable_to_non_nullable
          : previousRuns as int,
      runsTrendPct: runsTrendPct == const $CopyWithPlaceholder()
          ? _value.runsTrendPct
          // ignore: cast_nullable_to_non_nullable
          : runsTrendPct as double,
      daily: daily == const $CopyWithPlaceholder()
          ? _value.daily
          // ignore: cast_nullable_to_non_nullable
          : daily as List<EntitlementUsageTrendPoint>,
      members: members == const $CopyWithPlaceholder()
          ? _value.members
          // ignore: cast_nullable_to_non_nullable
          : members as List<EntitlementMemberUsageSummary>,
    );
  }
}

extension $EntitlementUsageTrendsResponseCopyWith
    on EntitlementUsageTrendsResponse {
  /// Returns a callable class that can be used as follows: `instanceOfEntitlementUsageTrendsResponse.copyWith(...)` or like so:`instanceOfEntitlementUsageTrendsResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$EntitlementUsageTrendsResponseCWProxy get copyWith =>
      _$EntitlementUsageTrendsResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

EntitlementUsageTrendsResponse _$EntitlementUsageTrendsResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'EntitlementUsageTrendsResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'account_id',
        'period',
        'window_days',
        'current_tokens',
        'previous_tokens',
        'tokens_trend_pct',
        'current_cost_cents',
        'previous_cost_cents',
        'cost_trend_pct',
        'current_runs',
        'previous_runs',
        'runs_trend_pct',
        'daily',
        'members',
      ],
    );
    final val = EntitlementUsageTrendsResponse(
      accountId: $checkedConvert('account_id', (v) => v as String),
      period: $checkedConvert('period', (v) => v as String),
      windowDays: $checkedConvert('window_days', (v) => (v as num).toInt()),
      currentTokens: $checkedConvert(
        'current_tokens',
        (v) => (v as num).toInt(),
      ),
      previousTokens: $checkedConvert(
        'previous_tokens',
        (v) => (v as num).toInt(),
      ),
      tokensTrendPct: $checkedConvert(
        'tokens_trend_pct',
        (v) => (v as num).toDouble(),
      ),
      currentCostCents: $checkedConvert(
        'current_cost_cents',
        (v) => (v as num).toInt(),
      ),
      previousCostCents: $checkedConvert(
        'previous_cost_cents',
        (v) => (v as num).toInt(),
      ),
      costTrendPct: $checkedConvert(
        'cost_trend_pct',
        (v) => (v as num).toDouble(),
      ),
      currentRuns: $checkedConvert('current_runs', (v) => (v as num).toInt()),
      previousRuns: $checkedConvert('previous_runs', (v) => (v as num).toInt()),
      runsTrendPct: $checkedConvert(
        'runs_trend_pct',
        (v) => (v as num).toDouble(),
      ),
      daily: $checkedConvert(
        'daily',
        (v) => (v as List<dynamic>)
            .map(
              (e) => EntitlementUsageTrendPoint.fromJson(
                e as Map<String, dynamic>,
              ),
            )
            .toList(),
      ),
      members: $checkedConvert(
        'members',
        (v) => (v as List<dynamic>)
            .map(
              (e) => EntitlementMemberUsageSummary.fromJson(
                e as Map<String, dynamic>,
              ),
            )
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'accountId': 'account_id',
    'windowDays': 'window_days',
    'currentTokens': 'current_tokens',
    'previousTokens': 'previous_tokens',
    'tokensTrendPct': 'tokens_trend_pct',
    'currentCostCents': 'current_cost_cents',
    'previousCostCents': 'previous_cost_cents',
    'costTrendPct': 'cost_trend_pct',
    'currentRuns': 'current_runs',
    'previousRuns': 'previous_runs',
    'runsTrendPct': 'runs_trend_pct',
  },
);

Map<String, dynamic> _$EntitlementUsageTrendsResponseToJson(
  EntitlementUsageTrendsResponse instance,
) => <String, dynamic>{
  'account_id': instance.accountId,
  'period': instance.period,
  'window_days': instance.windowDays,
  'current_tokens': instance.currentTokens,
  'previous_tokens': instance.previousTokens,
  'tokens_trend_pct': instance.tokensTrendPct,
  'current_cost_cents': instance.currentCostCents,
  'previous_cost_cents': instance.previousCostCents,
  'cost_trend_pct': instance.costTrendPct,
  'current_runs': instance.currentRuns,
  'previous_runs': instance.previousRuns,
  'runs_trend_pct': instance.runsTrendPct,
  'daily': instance.daily.map((e) => e.toJson()).toList(),
  'members': instance.members.map((e) => e.toJson()).toList(),
};
