// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'balance.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BalanceCWProxy {
  Balance balanceMicros(int balanceMicros);

  Balance reservedMicros(int reservedMicros);

  Balance availableMicros(int availableMicros);

  Balance currency(String currency);

  Balance updatedAt(DateTime? updatedAt);

  Balance monthlyCloudSpendMicros(int? monthlyCloudSpendMicros);

  Balance monthlyLimitMicros(int? monthlyLimitMicros);

  Balance alertThresholdPct(int? alertThresholdPct);

  Balance hardStopEnabled(bool? hardStopEnabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Balance(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Balance(...).copyWith(id: 12, name: "My name")
  /// ````
  Balance call({
    int balanceMicros,
    int reservedMicros,
    int availableMicros,
    String currency,
    DateTime? updatedAt,
    int? monthlyCloudSpendMicros,
    int? monthlyLimitMicros,
    int? alertThresholdPct,
    bool? hardStopEnabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBalance.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBalance.copyWith.fieldName(...)`
class _$BalanceCWProxyImpl implements _$BalanceCWProxy {
  const _$BalanceCWProxyImpl(this._value);

  final Balance _value;

  @override
  Balance balanceMicros(int balanceMicros) =>
      this(balanceMicros: balanceMicros);

  @override
  Balance reservedMicros(int reservedMicros) =>
      this(reservedMicros: reservedMicros);

  @override
  Balance availableMicros(int availableMicros) =>
      this(availableMicros: availableMicros);

  @override
  Balance currency(String currency) => this(currency: currency);

  @override
  Balance updatedAt(DateTime? updatedAt) => this(updatedAt: updatedAt);

  @override
  Balance monthlyCloudSpendMicros(int? monthlyCloudSpendMicros) =>
      this(monthlyCloudSpendMicros: monthlyCloudSpendMicros);

  @override
  Balance monthlyLimitMicros(int? monthlyLimitMicros) =>
      this(monthlyLimitMicros: monthlyLimitMicros);

  @override
  Balance alertThresholdPct(int? alertThresholdPct) =>
      this(alertThresholdPct: alertThresholdPct);

  @override
  Balance hardStopEnabled(bool? hardStopEnabled) =>
      this(hardStopEnabled: hardStopEnabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Balance(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Balance(...).copyWith(id: 12, name: "My name")
  /// ````
  Balance call({
    Object? balanceMicros = const $CopyWithPlaceholder(),
    Object? reservedMicros = const $CopyWithPlaceholder(),
    Object? availableMicros = const $CopyWithPlaceholder(),
    Object? currency = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
    Object? monthlyCloudSpendMicros = const $CopyWithPlaceholder(),
    Object? monthlyLimitMicros = const $CopyWithPlaceholder(),
    Object? alertThresholdPct = const $CopyWithPlaceholder(),
    Object? hardStopEnabled = const $CopyWithPlaceholder(),
  }) {
    return Balance(
      balanceMicros: balanceMicros == const $CopyWithPlaceholder()
          ? _value.balanceMicros
          // ignore: cast_nullable_to_non_nullable
          : balanceMicros as int,
      reservedMicros: reservedMicros == const $CopyWithPlaceholder()
          ? _value.reservedMicros
          // ignore: cast_nullable_to_non_nullable
          : reservedMicros as int,
      availableMicros: availableMicros == const $CopyWithPlaceholder()
          ? _value.availableMicros
          // ignore: cast_nullable_to_non_nullable
          : availableMicros as int,
      currency: currency == const $CopyWithPlaceholder()
          ? _value.currency
          // ignore: cast_nullable_to_non_nullable
          : currency as String,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime?,
      monthlyCloudSpendMicros:
          monthlyCloudSpendMicros == const $CopyWithPlaceholder()
          ? _value.monthlyCloudSpendMicros
          // ignore: cast_nullable_to_non_nullable
          : monthlyCloudSpendMicros as int?,
      monthlyLimitMicros: monthlyLimitMicros == const $CopyWithPlaceholder()
          ? _value.monthlyLimitMicros
          // ignore: cast_nullable_to_non_nullable
          : monthlyLimitMicros as int?,
      alertThresholdPct: alertThresholdPct == const $CopyWithPlaceholder()
          ? _value.alertThresholdPct
          // ignore: cast_nullable_to_non_nullable
          : alertThresholdPct as int?,
      hardStopEnabled: hardStopEnabled == const $CopyWithPlaceholder()
          ? _value.hardStopEnabled
          // ignore: cast_nullable_to_non_nullable
          : hardStopEnabled as bool?,
    );
  }
}

extension $BalanceCopyWith on Balance {
  /// Returns a callable class that can be used as follows: `instanceOfBalance.copyWith(...)` or like so:`instanceOfBalance.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BalanceCWProxy get copyWith => _$BalanceCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Balance _$BalanceFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Balance',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'balance_micros',
        'reserved_micros',
        'available_micros',
        'currency',
      ],
    );
    final val = Balance(
      balanceMicros: $checkedConvert(
        'balance_micros',
        (v) => (v as num).toInt(),
      ),
      reservedMicros: $checkedConvert(
        'reserved_micros',
        (v) => (v as num).toInt(),
      ),
      availableMicros: $checkedConvert(
        'available_micros',
        (v) => (v as num).toInt(),
      ),
      currency: $checkedConvert('currency', (v) => v as String),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      monthlyCloudSpendMicros: $checkedConvert(
        'monthly_cloud_spend_micros',
        (v) => (v as num?)?.toInt(),
      ),
      monthlyLimitMicros: $checkedConvert(
        'monthly_limit_micros',
        (v) => (v as num?)?.toInt(),
      ),
      alertThresholdPct: $checkedConvert(
        'alert_threshold_pct',
        (v) => (v as num?)?.toInt(),
      ),
      hardStopEnabled: $checkedConvert('hard_stop_enabled', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'balanceMicros': 'balance_micros',
    'reservedMicros': 'reserved_micros',
    'availableMicros': 'available_micros',
    'updatedAt': 'updated_at',
    'monthlyCloudSpendMicros': 'monthly_cloud_spend_micros',
    'monthlyLimitMicros': 'monthly_limit_micros',
    'alertThresholdPct': 'alert_threshold_pct',
    'hardStopEnabled': 'hard_stop_enabled',
  },
);

Map<String, dynamic> _$BalanceToJson(Balance instance) => <String, dynamic>{
  'balance_micros': instance.balanceMicros,
  'reserved_micros': instance.reservedMicros,
  'available_micros': instance.availableMicros,
  'currency': instance.currency,
  'updated_at': ?instance.updatedAt?.toIso8601String(),
  'monthly_cloud_spend_micros': ?instance.monthlyCloudSpendMicros,
  'monthly_limit_micros': ?instance.monthlyLimitMicros,
  'alert_threshold_pct': ?instance.alertThresholdPct,
  'hard_stop_enabled': ?instance.hardStopEnabled,
};
