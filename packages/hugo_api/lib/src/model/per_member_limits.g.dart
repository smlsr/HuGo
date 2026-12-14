// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'per_member_limits.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PerMemberLimitsCWProxy {
  PerMemberLimits enabled(bool enabled);

  PerMemberLimits monthlyTokensLimit(int monthlyTokensLimit);

  PerMemberLimits maxBotsPerMember(int maxBotsPerMember);

  PerMemberLimits maxCompanionsPerMember(int maxCompanionsPerMember);

  PerMemberLimits monthlyRunsLimit(int monthlyRunsLimit);

  PerMemberLimits monthlySpendCentsLimit(int monthlySpendCentsLimit);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerMemberLimits(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerMemberLimits(...).copyWith(id: 12, name: "My name")
  /// ````
  PerMemberLimits call({
    bool enabled,
    int monthlyTokensLimit,
    int maxBotsPerMember,
    int maxCompanionsPerMember,
    int monthlyRunsLimit,
    int monthlySpendCentsLimit,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPerMemberLimits.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPerMemberLimits.copyWith.fieldName(...)`
class _$PerMemberLimitsCWProxyImpl implements _$PerMemberLimitsCWProxy {
  const _$PerMemberLimitsCWProxyImpl(this._value);

  final PerMemberLimits _value;

  @override
  PerMemberLimits enabled(bool enabled) => this(enabled: enabled);

  @override
  PerMemberLimits monthlyTokensLimit(int monthlyTokensLimit) =>
      this(monthlyTokensLimit: monthlyTokensLimit);

  @override
  PerMemberLimits maxBotsPerMember(int maxBotsPerMember) =>
      this(maxBotsPerMember: maxBotsPerMember);

  @override
  PerMemberLimits maxCompanionsPerMember(int maxCompanionsPerMember) =>
      this(maxCompanionsPerMember: maxCompanionsPerMember);

  @override
  PerMemberLimits monthlyRunsLimit(int monthlyRunsLimit) =>
      this(monthlyRunsLimit: monthlyRunsLimit);

  @override
  PerMemberLimits monthlySpendCentsLimit(int monthlySpendCentsLimit) =>
      this(monthlySpendCentsLimit: monthlySpendCentsLimit);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerMemberLimits(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerMemberLimits(...).copyWith(id: 12, name: "My name")
  /// ````
  PerMemberLimits call({
    Object? enabled = const $CopyWithPlaceholder(),
    Object? monthlyTokensLimit = const $CopyWithPlaceholder(),
    Object? maxBotsPerMember = const $CopyWithPlaceholder(),
    Object? maxCompanionsPerMember = const $CopyWithPlaceholder(),
    Object? monthlyRunsLimit = const $CopyWithPlaceholder(),
    Object? monthlySpendCentsLimit = const $CopyWithPlaceholder(),
  }) {
    return PerMemberLimits(
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      monthlyTokensLimit: monthlyTokensLimit == const $CopyWithPlaceholder()
          ? _value.monthlyTokensLimit
          // ignore: cast_nullable_to_non_nullable
          : monthlyTokensLimit as int,
      maxBotsPerMember: maxBotsPerMember == const $CopyWithPlaceholder()
          ? _value.maxBotsPerMember
          // ignore: cast_nullable_to_non_nullable
          : maxBotsPerMember as int,
      maxCompanionsPerMember:
          maxCompanionsPerMember == const $CopyWithPlaceholder()
          ? _value.maxCompanionsPerMember
          // ignore: cast_nullable_to_non_nullable
          : maxCompanionsPerMember as int,
      monthlyRunsLimit: monthlyRunsLimit == const $CopyWithPlaceholder()
          ? _value.monthlyRunsLimit
          // ignore: cast_nullable_to_non_nullable
          : monthlyRunsLimit as int,
      monthlySpendCentsLimit:
          monthlySpendCentsLimit == const $CopyWithPlaceholder()
          ? _value.monthlySpendCentsLimit
          // ignore: cast_nullable_to_non_nullable
          : monthlySpendCentsLimit as int,
    );
  }
}

extension $PerMemberLimitsCopyWith on PerMemberLimits {
  /// Returns a callable class that can be used as follows: `instanceOfPerMemberLimits.copyWith(...)` or like so:`instanceOfPerMemberLimits.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PerMemberLimitsCWProxy get copyWith => _$PerMemberLimitsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PerMemberLimits _$PerMemberLimitsFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PerMemberLimits',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'enabled',
            'monthly_tokens_limit',
            'max_bots_per_member',
            'max_companions_per_member',
            'monthly_runs_limit',
            'monthly_spend_cents_limit',
          ],
        );
        final val = PerMemberLimits(
          enabled: $checkedConvert('enabled', (v) => v as bool),
          monthlyTokensLimit: $checkedConvert(
            'monthly_tokens_limit',
            (v) => (v as num).toInt(),
          ),
          maxBotsPerMember: $checkedConvert(
            'max_bots_per_member',
            (v) => (v as num).toInt(),
          ),
          maxCompanionsPerMember: $checkedConvert(
            'max_companions_per_member',
            (v) => (v as num).toInt(),
          ),
          monthlyRunsLimit: $checkedConvert(
            'monthly_runs_limit',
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
        'maxBotsPerMember': 'max_bots_per_member',
        'maxCompanionsPerMember': 'max_companions_per_member',
        'monthlyRunsLimit': 'monthly_runs_limit',
        'monthlySpendCentsLimit': 'monthly_spend_cents_limit',
      },
    );

Map<String, dynamic> _$PerMemberLimitsToJson(PerMemberLimits instance) =>
    <String, dynamic>{
      'enabled': instance.enabled,
      'monthly_tokens_limit': instance.monthlyTokensLimit,
      'max_bots_per_member': instance.maxBotsPerMember,
      'max_companions_per_member': instance.maxCompanionsPerMember,
      'monthly_runs_limit': instance.monthlyRunsLimit,
      'monthly_spend_cents_limit': instance.monthlySpendCentsLimit,
    };
