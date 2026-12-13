// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'usage_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UsageSummaryCWProxy {
  UsageSummary groupBy(UsageSummaryGroupByEnum groupBy);

  UsageSummary from(DateTime? from);

  UsageSummary to(DateTime? to);

  UsageSummary totalEvents(int totalEvents);

  UsageSummary totalTokens(UsageTokenCounts totalTokens);

  UsageSummary totalSeconds(int? totalSeconds);

  UsageSummary totalBytes(int? totalBytes);

  UsageSummary totalProviderCostMicros(int totalProviderCostMicros);

  UsageSummary totalMarkupMicros(int totalMarkupMicros);

  UsageSummary totalBilledMicros(int totalBilledMicros);

  UsageSummary totalEstimatedProviderMicros(int totalEstimatedProviderMicros);

  UsageSummary cloudBilledMicros(int cloudBilledMicros);

  UsageSummary byokEstimatedMicros(int byokEstimatedMicros);

  UsageSummary localEvents(int localEvents);

  UsageSummary groups(List<UsageSummaryGroup> groups);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageSummary call({
    UsageSummaryGroupByEnum groupBy,
    DateTime? from,
    DateTime? to,
    int totalEvents,
    UsageTokenCounts totalTokens,
    int? totalSeconds,
    int? totalBytes,
    int totalProviderCostMicros,
    int totalMarkupMicros,
    int totalBilledMicros,
    int totalEstimatedProviderMicros,
    int cloudBilledMicros,
    int byokEstimatedMicros,
    int localEvents,
    List<UsageSummaryGroup> groups,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUsageSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUsageSummary.copyWith.fieldName(...)`
class _$UsageSummaryCWProxyImpl implements _$UsageSummaryCWProxy {
  const _$UsageSummaryCWProxyImpl(this._value);

  final UsageSummary _value;

  @override
  UsageSummary groupBy(UsageSummaryGroupByEnum groupBy) =>
      this(groupBy: groupBy);

  @override
  UsageSummary from(DateTime? from) => this(from: from);

  @override
  UsageSummary to(DateTime? to) => this(to: to);

  @override
  UsageSummary totalEvents(int totalEvents) => this(totalEvents: totalEvents);

  @override
  UsageSummary totalTokens(UsageTokenCounts totalTokens) =>
      this(totalTokens: totalTokens);

  @override
  UsageSummary totalSeconds(int? totalSeconds) =>
      this(totalSeconds: totalSeconds);

  @override
  UsageSummary totalBytes(int? totalBytes) => this(totalBytes: totalBytes);

  @override
  UsageSummary totalProviderCostMicros(int totalProviderCostMicros) =>
      this(totalProviderCostMicros: totalProviderCostMicros);

  @override
  UsageSummary totalMarkupMicros(int totalMarkupMicros) =>
      this(totalMarkupMicros: totalMarkupMicros);

  @override
  UsageSummary totalBilledMicros(int totalBilledMicros) =>
      this(totalBilledMicros: totalBilledMicros);

  @override
  UsageSummary totalEstimatedProviderMicros(int totalEstimatedProviderMicros) =>
      this(totalEstimatedProviderMicros: totalEstimatedProviderMicros);

  @override
  UsageSummary cloudBilledMicros(int cloudBilledMicros) =>
      this(cloudBilledMicros: cloudBilledMicros);

  @override
  UsageSummary byokEstimatedMicros(int byokEstimatedMicros) =>
      this(byokEstimatedMicros: byokEstimatedMicros);

  @override
  UsageSummary localEvents(int localEvents) => this(localEvents: localEvents);

  @override
  UsageSummary groups(List<UsageSummaryGroup> groups) => this(groups: groups);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UsageSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UsageSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  UsageSummary call({
    Object? groupBy = const $CopyWithPlaceholder(),
    Object? from = const $CopyWithPlaceholder(),
    Object? to = const $CopyWithPlaceholder(),
    Object? totalEvents = const $CopyWithPlaceholder(),
    Object? totalTokens = const $CopyWithPlaceholder(),
    Object? totalSeconds = const $CopyWithPlaceholder(),
    Object? totalBytes = const $CopyWithPlaceholder(),
    Object? totalProviderCostMicros = const $CopyWithPlaceholder(),
    Object? totalMarkupMicros = const $CopyWithPlaceholder(),
    Object? totalBilledMicros = const $CopyWithPlaceholder(),
    Object? totalEstimatedProviderMicros = const $CopyWithPlaceholder(),
    Object? cloudBilledMicros = const $CopyWithPlaceholder(),
    Object? byokEstimatedMicros = const $CopyWithPlaceholder(),
    Object? localEvents = const $CopyWithPlaceholder(),
    Object? groups = const $CopyWithPlaceholder(),
  }) {
    return UsageSummary(
      groupBy: groupBy == const $CopyWithPlaceholder()
          ? _value.groupBy
          // ignore: cast_nullable_to_non_nullable
          : groupBy as UsageSummaryGroupByEnum,
      from: from == const $CopyWithPlaceholder()
          ? _value.from
          // ignore: cast_nullable_to_non_nullable
          : from as DateTime?,
      to: to == const $CopyWithPlaceholder()
          ? _value.to
          // ignore: cast_nullable_to_non_nullable
          : to as DateTime?,
      totalEvents: totalEvents == const $CopyWithPlaceholder()
          ? _value.totalEvents
          // ignore: cast_nullable_to_non_nullable
          : totalEvents as int,
      totalTokens: totalTokens == const $CopyWithPlaceholder()
          ? _value.totalTokens
          // ignore: cast_nullable_to_non_nullable
          : totalTokens as UsageTokenCounts,
      totalSeconds: totalSeconds == const $CopyWithPlaceholder()
          ? _value.totalSeconds
          // ignore: cast_nullable_to_non_nullable
          : totalSeconds as int?,
      totalBytes: totalBytes == const $CopyWithPlaceholder()
          ? _value.totalBytes
          // ignore: cast_nullable_to_non_nullable
          : totalBytes as int?,
      totalProviderCostMicros:
          totalProviderCostMicros == const $CopyWithPlaceholder()
          ? _value.totalProviderCostMicros
          // ignore: cast_nullable_to_non_nullable
          : totalProviderCostMicros as int,
      totalMarkupMicros: totalMarkupMicros == const $CopyWithPlaceholder()
          ? _value.totalMarkupMicros
          // ignore: cast_nullable_to_non_nullable
          : totalMarkupMicros as int,
      totalBilledMicros: totalBilledMicros == const $CopyWithPlaceholder()
          ? _value.totalBilledMicros
          // ignore: cast_nullable_to_non_nullable
          : totalBilledMicros as int,
      totalEstimatedProviderMicros:
          totalEstimatedProviderMicros == const $CopyWithPlaceholder()
          ? _value.totalEstimatedProviderMicros
          // ignore: cast_nullable_to_non_nullable
          : totalEstimatedProviderMicros as int,
      cloudBilledMicros: cloudBilledMicros == const $CopyWithPlaceholder()
          ? _value.cloudBilledMicros
          // ignore: cast_nullable_to_non_nullable
          : cloudBilledMicros as int,
      byokEstimatedMicros: byokEstimatedMicros == const $CopyWithPlaceholder()
          ? _value.byokEstimatedMicros
          // ignore: cast_nullable_to_non_nullable
          : byokEstimatedMicros as int,
      localEvents: localEvents == const $CopyWithPlaceholder()
          ? _value.localEvents
          // ignore: cast_nullable_to_non_nullable
          : localEvents as int,
      groups: groups == const $CopyWithPlaceholder()
          ? _value.groups
          // ignore: cast_nullable_to_non_nullable
          : groups as List<UsageSummaryGroup>,
    );
  }
}

extension $UsageSummaryCopyWith on UsageSummary {
  /// Returns a callable class that can be used as follows: `instanceOfUsageSummary.copyWith(...)` or like so:`instanceOfUsageSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UsageSummaryCWProxy get copyWith => _$UsageSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UsageSummary _$UsageSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UsageSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'group_by',
        'total_events',
        'total_tokens',
        'total_provider_cost_micros',
        'total_markup_micros',
        'total_billed_micros',
        'total_estimated_provider_micros',
        'cloud_billed_micros',
        'byok_estimated_micros',
        'local_events',
        'groups',
      ],
    );
    final val = UsageSummary(
      groupBy: $checkedConvert(
        'group_by',
        (v) => $enumDecode(_$UsageSummaryGroupByEnumEnumMap, v),
      ),
      from: $checkedConvert(
        'from',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      to: $checkedConvert(
        'to',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      totalEvents: $checkedConvert('total_events', (v) => (v as num).toInt()),
      totalTokens: $checkedConvert(
        'total_tokens',
        (v) => UsageTokenCounts.fromJson(v as Map<String, dynamic>),
      ),
      totalSeconds: $checkedConvert(
        'total_seconds',
        (v) => (v as num?)?.toInt(),
      ),
      totalBytes: $checkedConvert('total_bytes', (v) => (v as num?)?.toInt()),
      totalProviderCostMicros: $checkedConvert(
        'total_provider_cost_micros',
        (v) => (v as num).toInt(),
      ),
      totalMarkupMicros: $checkedConvert(
        'total_markup_micros',
        (v) => (v as num).toInt(),
      ),
      totalBilledMicros: $checkedConvert(
        'total_billed_micros',
        (v) => (v as num).toInt(),
      ),
      totalEstimatedProviderMicros: $checkedConvert(
        'total_estimated_provider_micros',
        (v) => (v as num).toInt(),
      ),
      cloudBilledMicros: $checkedConvert(
        'cloud_billed_micros',
        (v) => (v as num).toInt(),
      ),
      byokEstimatedMicros: $checkedConvert(
        'byok_estimated_micros',
        (v) => (v as num).toInt(),
      ),
      localEvents: $checkedConvert('local_events', (v) => (v as num).toInt()),
      groups: $checkedConvert(
        'groups',
        (v) => (v as List<dynamic>)
            .map((e) => UsageSummaryGroup.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'groupBy': 'group_by',
    'totalEvents': 'total_events',
    'totalTokens': 'total_tokens',
    'totalSeconds': 'total_seconds',
    'totalBytes': 'total_bytes',
    'totalProviderCostMicros': 'total_provider_cost_micros',
    'totalMarkupMicros': 'total_markup_micros',
    'totalBilledMicros': 'total_billed_micros',
    'totalEstimatedProviderMicros': 'total_estimated_provider_micros',
    'cloudBilledMicros': 'cloud_billed_micros',
    'byokEstimatedMicros': 'byok_estimated_micros',
    'localEvents': 'local_events',
  },
);

Map<String, dynamic> _$UsageSummaryToJson(UsageSummary instance) =>
    <String, dynamic>{
      'group_by': _$UsageSummaryGroupByEnumEnumMap[instance.groupBy]!,
      'from': ?instance.from?.toIso8601String(),
      'to': ?instance.to?.toIso8601String(),
      'total_events': instance.totalEvents,
      'total_tokens': instance.totalTokens.toJson(),
      'total_seconds': ?instance.totalSeconds,
      'total_bytes': ?instance.totalBytes,
      'total_provider_cost_micros': instance.totalProviderCostMicros,
      'total_markup_micros': instance.totalMarkupMicros,
      'total_billed_micros': instance.totalBilledMicros,
      'total_estimated_provider_micros': instance.totalEstimatedProviderMicros,
      'cloud_billed_micros': instance.cloudBilledMicros,
      'byok_estimated_micros': instance.byokEstimatedMicros,
      'local_events': instance.localEvents,
      'groups': instance.groups.map((e) => e.toJson()).toList(),
    };

const _$UsageSummaryGroupByEnumEnumMap = {
  UsageSummaryGroupByEnum.model: 'model',
  UsageSummaryGroupByEnum.sku: 'sku',
  UsageSummaryGroupByEnum.callKind: 'call_kind',
  UsageSummaryGroupByEnum.kind: 'kind',
  UsageSummaryGroupByEnum.provider: 'provider',
  UsageSummaryGroupByEnum.hostedBy: 'hosted_by',
  UsageSummaryGroupByEnum.bot: 'bot',
  UsageSummaryGroupByEnum.run: 'run',
  UsageSummaryGroupByEnum.day: 'day',
};
