// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_billing_budget_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutBillingBudgetRequestCWProxy {
  PutBillingBudgetRequest botId(String? botId);

  PutBillingBudgetRequest monthlyLimitMicros(int monthlyLimitMicros);

  PutBillingBudgetRequest alertThresholdPct(int? alertThresholdPct);

  PutBillingBudgetRequest hardStopEnabled(bool? hardStopEnabled);

  PutBillingBudgetRequest baseVersion(int? baseVersion);

  PutBillingBudgetRequest version(int? version);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutBillingBudgetRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutBillingBudgetRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutBillingBudgetRequest call({
    String? botId,
    int monthlyLimitMicros,
    int? alertThresholdPct,
    bool? hardStopEnabled,
    int? baseVersion,
    int? version,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutBillingBudgetRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutBillingBudgetRequest.copyWith.fieldName(...)`
class _$PutBillingBudgetRequestCWProxyImpl
    implements _$PutBillingBudgetRequestCWProxy {
  const _$PutBillingBudgetRequestCWProxyImpl(this._value);

  final PutBillingBudgetRequest _value;

  @override
  PutBillingBudgetRequest botId(String? botId) => this(botId: botId);

  @override
  PutBillingBudgetRequest monthlyLimitMicros(int monthlyLimitMicros) =>
      this(monthlyLimitMicros: monthlyLimitMicros);

  @override
  PutBillingBudgetRequest alertThresholdPct(int? alertThresholdPct) =>
      this(alertThresholdPct: alertThresholdPct);

  @override
  PutBillingBudgetRequest hardStopEnabled(bool? hardStopEnabled) =>
      this(hardStopEnabled: hardStopEnabled);

  @override
  PutBillingBudgetRequest baseVersion(int? baseVersion) =>
      this(baseVersion: baseVersion);

  @override
  PutBillingBudgetRequest version(int? version) => this(version: version);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutBillingBudgetRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutBillingBudgetRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutBillingBudgetRequest call({
    Object? botId = const $CopyWithPlaceholder(),
    Object? monthlyLimitMicros = const $CopyWithPlaceholder(),
    Object? alertThresholdPct = const $CopyWithPlaceholder(),
    Object? hardStopEnabled = const $CopyWithPlaceholder(),
    Object? baseVersion = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
  }) {
    return PutBillingBudgetRequest(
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
          : alertThresholdPct as int?,
      hardStopEnabled: hardStopEnabled == const $CopyWithPlaceholder()
          ? _value.hardStopEnabled
          // ignore: cast_nullable_to_non_nullable
          : hardStopEnabled as bool?,
      baseVersion: baseVersion == const $CopyWithPlaceholder()
          ? _value.baseVersion
          // ignore: cast_nullable_to_non_nullable
          : baseVersion as int?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
    );
  }
}

extension $PutBillingBudgetRequestCopyWith on PutBillingBudgetRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutBillingBudgetRequest.copyWith(...)` or like so:`instanceOfPutBillingBudgetRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutBillingBudgetRequestCWProxy get copyWith =>
      _$PutBillingBudgetRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutBillingBudgetRequest _$PutBillingBudgetRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutBillingBudgetRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['monthly_limit_micros']);
    final val = PutBillingBudgetRequest(
      botId: $checkedConvert('bot_id', (v) => v as String?),
      monthlyLimitMicros: $checkedConvert(
        'monthly_limit_micros',
        (v) => (v as num).toInt(),
      ),
      alertThresholdPct: $checkedConvert(
        'alert_threshold_pct',
        (v) => (v as num?)?.toInt(),
      ),
      hardStopEnabled: $checkedConvert('hard_stop_enabled', (v) => v as bool?),
      baseVersion: $checkedConvert('base_version', (v) => (v as num?)?.toInt()),
      version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'monthlyLimitMicros': 'monthly_limit_micros',
    'alertThresholdPct': 'alert_threshold_pct',
    'hardStopEnabled': 'hard_stop_enabled',
    'baseVersion': 'base_version',
  },
);

Map<String, dynamic> _$PutBillingBudgetRequestToJson(
  PutBillingBudgetRequest instance,
) => <String, dynamic>{
  'bot_id': ?instance.botId,
  'monthly_limit_micros': instance.monthlyLimitMicros,
  'alert_threshold_pct': ?instance.alertThresholdPct,
  'hard_stop_enabled': ?instance.hardStopEnabled,
  'base_version': ?instance.baseVersion,
  'version': ?instance.version,
};
