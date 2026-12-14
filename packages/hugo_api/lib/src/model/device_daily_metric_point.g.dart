// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_daily_metric_point.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceDailyMetricPointCWProxy {
  DeviceDailyMetricPoint date(String date);

  DeviceDailyMetricPoint costCents(int costCents);

  DeviceDailyMetricPoint tokens(int tokens);

  DeviceDailyMetricPoint taskCount(int taskCount);

  DeviceDailyMetricPoint errorCount(int errorCount);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceDailyMetricPoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceDailyMetricPoint(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceDailyMetricPoint call({
    String date,
    int costCents,
    int tokens,
    int taskCount,
    int errorCount,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceDailyMetricPoint.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceDailyMetricPoint.copyWith.fieldName(...)`
class _$DeviceDailyMetricPointCWProxyImpl
    implements _$DeviceDailyMetricPointCWProxy {
  const _$DeviceDailyMetricPointCWProxyImpl(this._value);

  final DeviceDailyMetricPoint _value;

  @override
  DeviceDailyMetricPoint date(String date) => this(date: date);

  @override
  DeviceDailyMetricPoint costCents(int costCents) => this(costCents: costCents);

  @override
  DeviceDailyMetricPoint tokens(int tokens) => this(tokens: tokens);

  @override
  DeviceDailyMetricPoint taskCount(int taskCount) => this(taskCount: taskCount);

  @override
  DeviceDailyMetricPoint errorCount(int errorCount) =>
      this(errorCount: errorCount);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceDailyMetricPoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceDailyMetricPoint(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceDailyMetricPoint call({
    Object? date = const $CopyWithPlaceholder(),
    Object? costCents = const $CopyWithPlaceholder(),
    Object? tokens = const $CopyWithPlaceholder(),
    Object? taskCount = const $CopyWithPlaceholder(),
    Object? errorCount = const $CopyWithPlaceholder(),
  }) {
    return DeviceDailyMetricPoint(
      date: date == const $CopyWithPlaceholder()
          ? _value.date
          // ignore: cast_nullable_to_non_nullable
          : date as String,
      costCents: costCents == const $CopyWithPlaceholder()
          ? _value.costCents
          // ignore: cast_nullable_to_non_nullable
          : costCents as int,
      tokens: tokens == const $CopyWithPlaceholder()
          ? _value.tokens
          // ignore: cast_nullable_to_non_nullable
          : tokens as int,
      taskCount: taskCount == const $CopyWithPlaceholder()
          ? _value.taskCount
          // ignore: cast_nullable_to_non_nullable
          : taskCount as int,
      errorCount: errorCount == const $CopyWithPlaceholder()
          ? _value.errorCount
          // ignore: cast_nullable_to_non_nullable
          : errorCount as int,
    );
  }
}

extension $DeviceDailyMetricPointCopyWith on DeviceDailyMetricPoint {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceDailyMetricPoint.copyWith(...)` or like so:`instanceOfDeviceDailyMetricPoint.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceDailyMetricPointCWProxy get copyWith =>
      _$DeviceDailyMetricPointCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceDailyMetricPoint _$DeviceDailyMetricPointFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DeviceDailyMetricPoint',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'date',
        'cost_cents',
        'tokens',
        'task_count',
        'error_count',
      ],
    );
    final val = DeviceDailyMetricPoint(
      date: $checkedConvert('date', (v) => v as String),
      costCents: $checkedConvert('cost_cents', (v) => (v as num).toInt()),
      tokens: $checkedConvert('tokens', (v) => (v as num).toInt()),
      taskCount: $checkedConvert('task_count', (v) => (v as num).toInt()),
      errorCount: $checkedConvert('error_count', (v) => (v as num).toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'costCents': 'cost_cents',
    'taskCount': 'task_count',
    'errorCount': 'error_count',
  },
);

Map<String, dynamic> _$DeviceDailyMetricPointToJson(
  DeviceDailyMetricPoint instance,
) => <String, dynamic>{
  'date': instance.date,
  'cost_cents': instance.costCents,
  'tokens': instance.tokens,
  'task_count': instance.taskCount,
  'error_count': instance.errorCount,
};
