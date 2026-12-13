// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_inference_metering_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformInferenceMeteringSummaryCWProxy {
  PlatformInferenceMeteringSummary periodDays(int periodDays);

  PlatformInferenceMeteringSummary totalRequests(int totalRequests);

  PlatformInferenceMeteringSummary totalInputTokens(int totalInputTokens);

  PlatformInferenceMeteringSummary totalOutputTokens(int totalOutputTokens);

  PlatformInferenceMeteringSummary totalCostMicros(int totalCostMicros);

  PlatformInferenceMeteringSummary activeOrgAccounts(int activeOrgAccounts);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformInferenceMeteringSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformInferenceMeteringSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformInferenceMeteringSummary call({
    int periodDays,
    int totalRequests,
    int totalInputTokens,
    int totalOutputTokens,
    int totalCostMicros,
    int activeOrgAccounts,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformInferenceMeteringSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformInferenceMeteringSummary.copyWith.fieldName(...)`
class _$PlatformInferenceMeteringSummaryCWProxyImpl
    implements _$PlatformInferenceMeteringSummaryCWProxy {
  const _$PlatformInferenceMeteringSummaryCWProxyImpl(this._value);

  final PlatformInferenceMeteringSummary _value;

  @override
  PlatformInferenceMeteringSummary periodDays(int periodDays) =>
      this(periodDays: periodDays);

  @override
  PlatformInferenceMeteringSummary totalRequests(int totalRequests) =>
      this(totalRequests: totalRequests);

  @override
  PlatformInferenceMeteringSummary totalInputTokens(int totalInputTokens) =>
      this(totalInputTokens: totalInputTokens);

  @override
  PlatformInferenceMeteringSummary totalOutputTokens(int totalOutputTokens) =>
      this(totalOutputTokens: totalOutputTokens);

  @override
  PlatformInferenceMeteringSummary totalCostMicros(int totalCostMicros) =>
      this(totalCostMicros: totalCostMicros);

  @override
  PlatformInferenceMeteringSummary activeOrgAccounts(int activeOrgAccounts) =>
      this(activeOrgAccounts: activeOrgAccounts);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformInferenceMeteringSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformInferenceMeteringSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformInferenceMeteringSummary call({
    Object? periodDays = const $CopyWithPlaceholder(),
    Object? totalRequests = const $CopyWithPlaceholder(),
    Object? totalInputTokens = const $CopyWithPlaceholder(),
    Object? totalOutputTokens = const $CopyWithPlaceholder(),
    Object? totalCostMicros = const $CopyWithPlaceholder(),
    Object? activeOrgAccounts = const $CopyWithPlaceholder(),
  }) {
    return PlatformInferenceMeteringSummary(
      periodDays: periodDays == const $CopyWithPlaceholder()
          ? _value.periodDays
          // ignore: cast_nullable_to_non_nullable
          : periodDays as int,
      totalRequests: totalRequests == const $CopyWithPlaceholder()
          ? _value.totalRequests
          // ignore: cast_nullable_to_non_nullable
          : totalRequests as int,
      totalInputTokens: totalInputTokens == const $CopyWithPlaceholder()
          ? _value.totalInputTokens
          // ignore: cast_nullable_to_non_nullable
          : totalInputTokens as int,
      totalOutputTokens: totalOutputTokens == const $CopyWithPlaceholder()
          ? _value.totalOutputTokens
          // ignore: cast_nullable_to_non_nullable
          : totalOutputTokens as int,
      totalCostMicros: totalCostMicros == const $CopyWithPlaceholder()
          ? _value.totalCostMicros
          // ignore: cast_nullable_to_non_nullable
          : totalCostMicros as int,
      activeOrgAccounts: activeOrgAccounts == const $CopyWithPlaceholder()
          ? _value.activeOrgAccounts
          // ignore: cast_nullable_to_non_nullable
          : activeOrgAccounts as int,
    );
  }
}

extension $PlatformInferenceMeteringSummaryCopyWith
    on PlatformInferenceMeteringSummary {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformInferenceMeteringSummary.copyWith(...)` or like so:`instanceOfPlatformInferenceMeteringSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformInferenceMeteringSummaryCWProxy get copyWith =>
      _$PlatformInferenceMeteringSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformInferenceMeteringSummary _$PlatformInferenceMeteringSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformInferenceMeteringSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'period_days',
        'total_requests',
        'total_input_tokens',
        'total_output_tokens',
        'total_cost_micros',
        'active_org_accounts',
      ],
    );
    final val = PlatformInferenceMeteringSummary(
      periodDays: $checkedConvert('period_days', (v) => (v as num).toInt()),
      totalRequests: $checkedConvert(
        'total_requests',
        (v) => (v as num).toInt(),
      ),
      totalInputTokens: $checkedConvert(
        'total_input_tokens',
        (v) => (v as num).toInt(),
      ),
      totalOutputTokens: $checkedConvert(
        'total_output_tokens',
        (v) => (v as num).toInt(),
      ),
      totalCostMicros: $checkedConvert(
        'total_cost_micros',
        (v) => (v as num).toInt(),
      ),
      activeOrgAccounts: $checkedConvert(
        'active_org_accounts',
        (v) => (v as num).toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'periodDays': 'period_days',
    'totalRequests': 'total_requests',
    'totalInputTokens': 'total_input_tokens',
    'totalOutputTokens': 'total_output_tokens',
    'totalCostMicros': 'total_cost_micros',
    'activeOrgAccounts': 'active_org_accounts',
  },
);

Map<String, dynamic> _$PlatformInferenceMeteringSummaryToJson(
  PlatformInferenceMeteringSummary instance,
) => <String, dynamic>{
  'period_days': instance.periodDays,
  'total_requests': instance.totalRequests,
  'total_input_tokens': instance.totalInputTokens,
  'total_output_tokens': instance.totalOutputTokens,
  'total_cost_micros': instance.totalCostMicros,
  'active_org_accounts': instance.activeOrgAccounts,
};
