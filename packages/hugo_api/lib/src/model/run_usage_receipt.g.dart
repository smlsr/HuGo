// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run_usage_receipt.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunUsageReceiptCWProxy {
  RunUsageReceipt runId(String runId);

  RunUsageReceipt cloudBilled(RunUsageBucket cloudBilled);

  RunUsageReceipt byok(RunUsageBucket byok);

  RunUsageReceipt local(RunUsageBucket local);

  RunUsageReceipt platformIncluded(RunUsageBucket platformIncluded);

  RunUsageReceipt byCallKind(Map<String, RunUsageBucket> byCallKind);

  RunUsageReceipt totalEvents(int totalEvents);

  RunUsageReceipt totalTokens(UsageTokenCounts totalTokens);

  RunUsageReceipt totalBilledMicros(int totalBilledMicros);

  RunUsageReceipt totalEstimatedProviderMicros(
    int totalEstimatedProviderMicros,
  );

  RunUsageReceipt items(List<RunUsageItem> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunUsageReceipt(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunUsageReceipt(...).copyWith(id: 12, name: "My name")
  /// ````
  RunUsageReceipt call({
    String runId,
    RunUsageBucket cloudBilled,
    RunUsageBucket byok,
    RunUsageBucket local,
    RunUsageBucket platformIncluded,
    Map<String, RunUsageBucket> byCallKind,
    int totalEvents,
    UsageTokenCounts totalTokens,
    int totalBilledMicros,
    int totalEstimatedProviderMicros,
    List<RunUsageItem> items,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRunUsageReceipt.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRunUsageReceipt.copyWith.fieldName(...)`
class _$RunUsageReceiptCWProxyImpl implements _$RunUsageReceiptCWProxy {
  const _$RunUsageReceiptCWProxyImpl(this._value);

  final RunUsageReceipt _value;

  @override
  RunUsageReceipt runId(String runId) => this(runId: runId);

  @override
  RunUsageReceipt cloudBilled(RunUsageBucket cloudBilled) =>
      this(cloudBilled: cloudBilled);

  @override
  RunUsageReceipt byok(RunUsageBucket byok) => this(byok: byok);

  @override
  RunUsageReceipt local(RunUsageBucket local) => this(local: local);

  @override
  RunUsageReceipt platformIncluded(RunUsageBucket platformIncluded) =>
      this(platformIncluded: platformIncluded);

  @override
  RunUsageReceipt byCallKind(Map<String, RunUsageBucket> byCallKind) =>
      this(byCallKind: byCallKind);

  @override
  RunUsageReceipt totalEvents(int totalEvents) =>
      this(totalEvents: totalEvents);

  @override
  RunUsageReceipt totalTokens(UsageTokenCounts totalTokens) =>
      this(totalTokens: totalTokens);

  @override
  RunUsageReceipt totalBilledMicros(int totalBilledMicros) =>
      this(totalBilledMicros: totalBilledMicros);

  @override
  RunUsageReceipt totalEstimatedProviderMicros(
    int totalEstimatedProviderMicros,
  ) => this(totalEstimatedProviderMicros: totalEstimatedProviderMicros);

  @override
  RunUsageReceipt items(List<RunUsageItem> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunUsageReceipt(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunUsageReceipt(...).copyWith(id: 12, name: "My name")
  /// ````
  RunUsageReceipt call({
    Object? runId = const $CopyWithPlaceholder(),
    Object? cloudBilled = const $CopyWithPlaceholder(),
    Object? byok = const $CopyWithPlaceholder(),
    Object? local = const $CopyWithPlaceholder(),
    Object? platformIncluded = const $CopyWithPlaceholder(),
    Object? byCallKind = const $CopyWithPlaceholder(),
    Object? totalEvents = const $CopyWithPlaceholder(),
    Object? totalTokens = const $CopyWithPlaceholder(),
    Object? totalBilledMicros = const $CopyWithPlaceholder(),
    Object? totalEstimatedProviderMicros = const $CopyWithPlaceholder(),
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return RunUsageReceipt(
      runId: runId == const $CopyWithPlaceholder()
          ? _value.runId
          // ignore: cast_nullable_to_non_nullable
          : runId as String,
      cloudBilled: cloudBilled == const $CopyWithPlaceholder()
          ? _value.cloudBilled
          // ignore: cast_nullable_to_non_nullable
          : cloudBilled as RunUsageBucket,
      byok: byok == const $CopyWithPlaceholder()
          ? _value.byok
          // ignore: cast_nullable_to_non_nullable
          : byok as RunUsageBucket,
      local: local == const $CopyWithPlaceholder()
          ? _value.local
          // ignore: cast_nullable_to_non_nullable
          : local as RunUsageBucket,
      platformIncluded: platformIncluded == const $CopyWithPlaceholder()
          ? _value.platformIncluded
          // ignore: cast_nullable_to_non_nullable
          : platformIncluded as RunUsageBucket,
      byCallKind: byCallKind == const $CopyWithPlaceholder()
          ? _value.byCallKind
          // ignore: cast_nullable_to_non_nullable
          : byCallKind as Map<String, RunUsageBucket>,
      totalEvents: totalEvents == const $CopyWithPlaceholder()
          ? _value.totalEvents
          // ignore: cast_nullable_to_non_nullable
          : totalEvents as int,
      totalTokens: totalTokens == const $CopyWithPlaceholder()
          ? _value.totalTokens
          // ignore: cast_nullable_to_non_nullable
          : totalTokens as UsageTokenCounts,
      totalBilledMicros: totalBilledMicros == const $CopyWithPlaceholder()
          ? _value.totalBilledMicros
          // ignore: cast_nullable_to_non_nullable
          : totalBilledMicros as int,
      totalEstimatedProviderMicros:
          totalEstimatedProviderMicros == const $CopyWithPlaceholder()
          ? _value.totalEstimatedProviderMicros
          // ignore: cast_nullable_to_non_nullable
          : totalEstimatedProviderMicros as int,
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<RunUsageItem>,
    );
  }
}

extension $RunUsageReceiptCopyWith on RunUsageReceipt {
  /// Returns a callable class that can be used as follows: `instanceOfRunUsageReceipt.copyWith(...)` or like so:`instanceOfRunUsageReceipt.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunUsageReceiptCWProxy get copyWith => _$RunUsageReceiptCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RunUsageReceipt _$RunUsageReceiptFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RunUsageReceipt',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'run_id',
        'cloud_billed',
        'byok',
        'local',
        'platform_included',
        'by_call_kind',
        'total_events',
        'total_tokens',
        'total_billed_micros',
        'total_estimated_provider_micros',
        'items',
      ],
    );
    final val = RunUsageReceipt(
      runId: $checkedConvert('run_id', (v) => v as String),
      cloudBilled: $checkedConvert(
        'cloud_billed',
        (v) => RunUsageBucket.fromJson(v as Map<String, dynamic>),
      ),
      byok: $checkedConvert(
        'byok',
        (v) => RunUsageBucket.fromJson(v as Map<String, dynamic>),
      ),
      local: $checkedConvert(
        'local',
        (v) => RunUsageBucket.fromJson(v as Map<String, dynamic>),
      ),
      platformIncluded: $checkedConvert(
        'platform_included',
        (v) => RunUsageBucket.fromJson(v as Map<String, dynamic>),
      ),
      byCallKind: $checkedConvert(
        'by_call_kind',
        (v) => (v as Map<String, dynamic>).map(
          (k, e) =>
              MapEntry(k, RunUsageBucket.fromJson(e as Map<String, dynamic>)),
        ),
      ),
      totalEvents: $checkedConvert('total_events', (v) => (v as num).toInt()),
      totalTokens: $checkedConvert(
        'total_tokens',
        (v) => UsageTokenCounts.fromJson(v as Map<String, dynamic>),
      ),
      totalBilledMicros: $checkedConvert(
        'total_billed_micros',
        (v) => (v as num).toInt(),
      ),
      totalEstimatedProviderMicros: $checkedConvert(
        'total_estimated_provider_micros',
        (v) => (v as num).toInt(),
      ),
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => RunUsageItem.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'runId': 'run_id',
    'cloudBilled': 'cloud_billed',
    'platformIncluded': 'platform_included',
    'byCallKind': 'by_call_kind',
    'totalEvents': 'total_events',
    'totalTokens': 'total_tokens',
    'totalBilledMicros': 'total_billed_micros',
    'totalEstimatedProviderMicros': 'total_estimated_provider_micros',
  },
);

Map<String, dynamic> _$RunUsageReceiptToJson(
  RunUsageReceipt instance,
) => <String, dynamic>{
  'run_id': instance.runId,
  'cloud_billed': instance.cloudBilled.toJson(),
  'byok': instance.byok.toJson(),
  'local': instance.local.toJson(),
  'platform_included': instance.platformIncluded.toJson(),
  'by_call_kind': instance.byCallKind.map((k, e) => MapEntry(k, e.toJson())),
  'total_events': instance.totalEvents,
  'total_tokens': instance.totalTokens.toJson(),
  'total_billed_micros': instance.totalBilledMicros,
  'total_estimated_provider_micros': instance.totalEstimatedProviderMicros,
  'items': instance.items.map((e) => e.toJson()).toList(),
};
