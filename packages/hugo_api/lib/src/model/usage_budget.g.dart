// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'usage_budget.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UsageBudgetCWProxy {
  UsageBudget id(String id);

  UsageBudget botId(String? botId);

  UsageBudget monthlyLimitMicros(int monthlyLimitMicros);

  UsageBudget alertThresholdPct(int alertThresholdPct);

  UsageBudget hardStopEnabled(bool hardStopEnabled);

  UsageBudget lastAlertPeriod(String? lastAlertPeriod);

  UsageBudget version(int version);

  UsageBudget updatedAt(DateTime updatedAt);

  UsageBudget createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageBudget(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageBudget(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageBudget call({
    String id,
    String? botId,
    int monthlyLimitMicros,
    int alertThresholdPct,
    bool hardStopEnabled,
    String? lastAlertPeriod,
    int version,
    DateTime updatedAt,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUsageBudget.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUsageBudget.copyWith.fieldName(...)`
class _$UsageBudgetCWProxyImpl implements _$UsageBudgetCWProxy {
  const _$UsageBudgetCWProxyImpl(this._value);

  final UsageBudget _value;

  @override
  UsageBudget id(String id) => this(id: id);

  @override
  UsageBudget botId(String? botId) => this(botId: botId);

  @override
  UsageBudget monthlyLimitMicros(int monthlyLimitMicros) =>
      this(monthlyLimitMicros: monthlyLimitMicros);

  @override
  UsageBudget alertThresholdPct(int alertThresholdPct) =>
      this(alertThresholdPct: alertThresholdPct);

  @override
  UsageBudget hardStopEnabled(bool hardStopEnabled) =>
      this(hardStopEnabled: hardStopEnabled);

  @override
  UsageBudget lastAlertPeriod(String? lastAlertPeriod) =>
      this(lastAlertPeriod: lastAlertPeriod);

  @override
  UsageBudget version(int version) => this(version: version);

  @override
  UsageBudget updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  UsageBudget createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageBudget(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageBudget(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageBudget call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? monthlyLimitMicros = const $CopyWithPlaceholder(),
    Object? alertThresholdPct = const $CopyWithPlaceholder(),
    Object? hardStopEnabled = const $CopyWithPlaceholder(),
    Object? lastAlertPeriod = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return UsageBudget(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      monthlyLimitMicros: monthlyLimitMicros == const $CopyWithPlaceholder()
          ? _value.monthlyLimitMicros
          // ignore: cast_nullable_to_non_nullable
          : monthlyLimitMicros as int,
      alertThresholdPct: alertThresholdPct == const $CopyWithPlaceholder()
          ? _value.alertThresholdPct
          // ignore: cast_nullable_to_non_nullable
          : alertThresholdPct as int,
      hardStopEnabled: hardStopEnabled == const $CopyWithPlaceholder()
          ? _value.hardStopEnabled
          // ignore: cast_nullable_to_non_nullable
          : hardStopEnabled as bool,
      lastAlertPeriod: lastAlertPeriod == const $CopyWithPlaceholder()
          ? _value.lastAlertPeriod
          // ignore: cast_nullable_to_non_nullable
          : lastAlertPeriod as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $UsageBudgetCopyWith on UsageBudget {
  /// Returns a callable class that can be used as follows: `instanceOfUsageBudget.copyWith(...)` or like so:`instanceOfUsageBudget.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UsageBudgetCWProxy get copyWith => _$UsageBudgetCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UsageBudget _$UsageBudgetFromJson(Map<String, dynamic> json) => $checkedCreate(
  'UsageBudget',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'monthly_limit_micros',
        'alert_threshold_pct',
        'hard_stop_enabled',
        'version',
        'updated_at',
        'created_at',
      ],
    );
    final val = UsageBudget(
      id: $checkedConvert('id', (v) => v as String),
      botId: $checkedConvert('bot_id', (v) => v as String?),
      monthlyLimitMicros: $checkedConvert(
        'monthly_limit_micros',
        (v) => (v as num).toInt(),
      ),
      alertThresholdPct: $checkedConvert(
        'alert_threshold_pct',
        (v) => (v as num).toInt(),
      ),
      hardStopEnabled: $checkedConvert('hard_stop_enabled', (v) => v as bool),
      lastAlertPeriod: $checkedConvert(
        'last_alert_period',
        (v) => v as String?,
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      updatedAt: $checkedConvert(
        'updated_at',
        (v) => DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'monthlyLimitMicros': 'monthly_limit_micros',
    'alertThresholdPct': 'alert_threshold_pct',
    'hardStopEnabled': 'hard_stop_enabled',
    'lastAlertPeriod': 'last_alert_period',
    'updatedAt': 'updated_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$UsageBudgetToJson(UsageBudget instance) =>
    <String, dynamic>{
      'id': instance.id,
      'bot_id': ?instance.botId,
      'monthly_limit_micros': instance.monthlyLimitMicros,
      'alert_threshold_pct': instance.alertThresholdPct,
      'hard_stop_enabled': instance.hardStopEnabled,
      'last_alert_period': ?instance.lastAlertPeriod,
      'version': instance.version,
      'updated_at': instance.updatedAt.toIso8601String(),
      'created_at': instance.createdAt.toIso8601String(),
    };
