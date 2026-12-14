// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'aggregate_team_limits.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AggregateTeamLimitsCWProxy {
  AggregateTeamLimits enabled(bool enabled);

  AggregateTeamLimits monthlyTokensLimit(int monthlyTokensLimit);

  AggregateTeamLimits maxSeats(int maxSeats);

  AggregateTeamLimits maxBots(int maxBots);

  AggregateTeamLimits maxCompanions(int maxCompanions);

  AggregateTeamLimits maxConcurrentRuns(int maxConcurrentRuns);

  AggregateTeamLimits monthlySpendCentsLimit(int monthlySpendCentsLimit);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AggregateTeamLimits(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AggregateTeamLimits(...).copyWith(id: 12, name: "My name")
  /// ````
  AggregateTeamLimits call({
    bool enabled,
    int monthlyTokensLimit,
    int maxSeats,
    int maxBots,
    int maxCompanions,
    int maxConcurrentRuns,
    int monthlySpendCentsLimit,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAggregateTeamLimits.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAggregateTeamLimits.copyWith.fieldName(...)`
class _$AggregateTeamLimitsCWProxyImpl implements _$AggregateTeamLimitsCWProxy {
  const _$AggregateTeamLimitsCWProxyImpl(this._value);

  final AggregateTeamLimits _value;

  @override
  AggregateTeamLimits enabled(bool enabled) => this(enabled: enabled);

  @override
  AggregateTeamLimits monthlyTokensLimit(int monthlyTokensLimit) =>
      this(monthlyTokensLimit: monthlyTokensLimit);

  @override
  AggregateTeamLimits maxSeats(int maxSeats) => this(maxSeats: maxSeats);

  @override
  AggregateTeamLimits maxBots(int maxBots) => this(maxBots: maxBots);

  @override
  AggregateTeamLimits maxCompanions(int maxCompanions) =>
      this(maxCompanions: maxCompanions);

  @override
  AggregateTeamLimits maxConcurrentRuns(int maxConcurrentRuns) =>
      this(maxConcurrentRuns: maxConcurrentRuns);

  @override
  AggregateTeamLimits monthlySpendCentsLimit(int monthlySpendCentsLimit) =>
      this(monthlySpendCentsLimit: monthlySpendCentsLimit);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AggregateTeamLimits(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AggregateTeamLimits(...).copyWith(id: 12, name: "My name")
  /// ````
  AggregateTeamLimits call({
    Object? enabled = const $CopyWithPlaceholder(),
    Object? monthlyTokensLimit = const $CopyWithPlaceholder(),
    Object? maxSeats = const $CopyWithPlaceholder(),
    Object? maxBots = const $CopyWithPlaceholder(),
    Object? maxCompanions = const $CopyWithPlaceholder(),
    Object? maxConcurrentRuns = const $CopyWithPlaceholder(),
    Object? monthlySpendCentsLimit = const $CopyWithPlaceholder(),
  }) {
    return AggregateTeamLimits(
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      monthlyTokensLimit: monthlyTokensLimit == const $CopyWithPlaceholder()
          ? _value.monthlyTokensLimit
          // ignore: cast_nullable_to_non_nullable
          : monthlyTokensLimit as int,
      maxSeats: maxSeats == const $CopyWithPlaceholder()
          ? _value.maxSeats
          // ignore: cast_nullable_to_non_nullable
          : maxSeats as int,
      maxBots: maxBots == const $CopyWithPlaceholder()
          ? _value.maxBots
          // ignore: cast_nullable_to_non_nullable
          : maxBots as int,
      maxCompanions: maxCompanions == const $CopyWithPlaceholder()
          ? _value.maxCompanions
          // ignore: cast_nullable_to_non_nullable
          : maxCompanions as int,
      maxConcurrentRuns: maxConcurrentRuns == const $CopyWithPlaceholder()
          ? _value.maxConcurrentRuns
          // ignore: cast_nullable_to_non_nullable
          : maxConcurrentRuns as int,
      monthlySpendCentsLimit:
          monthlySpendCentsLimit == const $CopyWithPlaceholder()
          ? _value.monthlySpendCentsLimit
          // ignore: cast_nullable_to_non_nullable
          : monthlySpendCentsLimit as int,
    );
  }
}

extension $AggregateTeamLimitsCopyWith on AggregateTeamLimits {
  /// Returns a callable class that can be used as follows: `instanceOfAggregateTeamLimits.copyWith(...)` or like so:`instanceOfAggregateTeamLimits.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AggregateTeamLimitsCWProxy get copyWith =>
      _$AggregateTeamLimitsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AggregateTeamLimits _$AggregateTeamLimitsFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'AggregateTeamLimits',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'enabled',
            'monthly_tokens_limit',
            'max_seats',
            'max_bots',
            'max_companions',
            'max_concurrent_runs',
            'monthly_spend_cents_limit',
          ],
        );
        final val = AggregateTeamLimits(
          enabled: $checkedConvert('enabled', (v) => v as bool),
          monthlyTokensLimit: $checkedConvert(
            'monthly_tokens_limit',
            (v) => (v as num).toInt(),
          ),
          maxSeats: $checkedConvert('max_seats', (v) => (v as num).toInt()),
          maxBots: $checkedConvert('max_bots', (v) => (v as num).toInt()),
          maxCompanions: $checkedConvert(
            'max_companions',
            (v) => (v as num).toInt(),
          ),
          maxConcurrentRuns: $checkedConvert(
            'max_concurrent_runs',
            (v) => (v as num).toInt(),
          ),
          monthlySpendCentsLimit: $checkedConvert(
            'monthly_spend_cents_limit',
            (v) => (v as num).toInt(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'monthlyTokensLimit': 'monthly_tokens_limit',
        'maxSeats': 'max_seats',
        'maxBots': 'max_bots',
        'maxCompanions': 'max_companions',
        'maxConcurrentRuns': 'max_concurrent_runs',
        'monthlySpendCentsLimit': 'monthly_spend_cents_limit',
      },
    );

Map<String, dynamic> _$AggregateTeamLimitsToJson(
  AggregateTeamLimits instance,
) => <String, dynamic>{
  'enabled': instance.enabled,
  'monthly_tokens_limit': instance.monthlyTokensLimit,
  'max_seats': instance.maxSeats,
  'max_bots': instance.maxBots,
  'max_companions': instance.maxCompanions,
  'max_concurrent_runs': instance.maxConcurrentRuns,
  'monthly_spend_cents_limit': instance.monthlySpendCentsLimit,
};
