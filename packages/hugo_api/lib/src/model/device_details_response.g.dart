// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_details_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceDetailsResponseCWProxy {
  DeviceDetailsResponse device(Device device);

  DeviceDetailsResponse currentPeriodStart(DateTime currentPeriodStart);

  DeviceDetailsResponse currentPeriodEnd(DateTime currentPeriodEnd);

  DeviceDetailsResponse currentCostCents(int currentCostCents);

  DeviceDetailsResponse currentCostMicros(int currentCostMicros);

  DeviceDetailsResponse currentTokens(int currentTokens);

  DeviceDetailsResponse activeTaskCount(int activeTaskCount);

  DeviceDetailsResponse totalTaskCount(int totalTaskCount);

  DeviceDetailsResponse currentTasks(List<DeviceTaskSummary> currentTasks);

  DeviceDetailsResponse dailySeries(List<DeviceDailyMetricPoint> dailySeries);

  DeviceDetailsResponse history(List<DeviceHistoryEvent> history);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceDetailsResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceDetailsResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceDetailsResponse call({
    Device device,
    DateTime currentPeriodStart,
    DateTime currentPeriodEnd,
    int currentCostCents,
    int currentCostMicros,
    int currentTokens,
    int activeTaskCount,
    int totalTaskCount,
    List<DeviceTaskSummary> currentTasks,
    List<DeviceDailyMetricPoint> dailySeries,
    List<DeviceHistoryEvent> history,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceDetailsResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceDetailsResponse.copyWith.fieldName(...)`
class _$DeviceDetailsResponseCWProxyImpl
    implements _$DeviceDetailsResponseCWProxy {
  const _$DeviceDetailsResponseCWProxyImpl(this._value);

  final DeviceDetailsResponse _value;

  @override
  DeviceDetailsResponse device(Device device) => this(device: device);

  @override
  DeviceDetailsResponse currentPeriodStart(DateTime currentPeriodStart) =>
      this(currentPeriodStart: currentPeriodStart);

  @override
  DeviceDetailsResponse currentPeriodEnd(DateTime currentPeriodEnd) =>
      this(currentPeriodEnd: currentPeriodEnd);

  @override
  DeviceDetailsResponse currentCostCents(int currentCostCents) =>
      this(currentCostCents: currentCostCents);

  @override
  DeviceDetailsResponse currentCostMicros(int currentCostMicros) =>
      this(currentCostMicros: currentCostMicros);

  @override
  DeviceDetailsResponse currentTokens(int currentTokens) =>
      this(currentTokens: currentTokens);

  @override
  DeviceDetailsResponse activeTaskCount(int activeTaskCount) =>
      this(activeTaskCount: activeTaskCount);

  @override
  DeviceDetailsResponse totalTaskCount(int totalTaskCount) =>
      this(totalTaskCount: totalTaskCount);

  @override
  DeviceDetailsResponse currentTasks(List<DeviceTaskSummary> currentTasks) =>
      this(currentTasks: currentTasks);

  @override
  DeviceDetailsResponse dailySeries(List<DeviceDailyMetricPoint> dailySeries) =>
      this(dailySeries: dailySeries);

  @override
  DeviceDetailsResponse history(List<DeviceHistoryEvent> history) =>
      this(history: history);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceDetailsResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceDetailsResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceDetailsResponse call({
    Object? device = const $CopyWithPlaceholder(),
    Object? currentPeriodStart = const $CopyWithPlaceholder(),
    Object? currentPeriodEnd = const $CopyWithPlaceholder(),
    Object? currentCostCents = const $CopyWithPlaceholder(),
    Object? currentCostMicros = const $CopyWithPlaceholder(),
    Object? currentTokens = const $CopyWithPlaceholder(),
    Object? activeTaskCount = const $CopyWithPlaceholder(),
    Object? totalTaskCount = const $CopyWithPlaceholder(),
    Object? currentTasks = const $CopyWithPlaceholder(),
    Object? dailySeries = const $CopyWithPlaceholder(),
    Object? history = const $CopyWithPlaceholder(),
  }) {
    return DeviceDetailsResponse(
      device: device == const $CopyWithPlaceholder()
          ? _value.device
          // ignore: cast_nullable_to_non_nullable
          : device as Device,
      currentPeriodStart: currentPeriodStart == const $CopyWithPlaceholder()
          ? _value.currentPeriodStart
          // ignore: cast_nullable_to_non_nullable
          : currentPeriodStart as DateTime,
      currentPeriodEnd: currentPeriodEnd == const $CopyWithPlaceholder()
          ? _value.currentPeriodEnd
          // ignore: cast_nullable_to_non_nullable
          : currentPeriodEnd as DateTime,
      currentCostCents: currentCostCents == const $CopyWithPlaceholder()
          ? _value.currentCostCents
          // ignore: cast_nullable_to_non_nullable
          : currentCostCents as int,
      currentCostMicros: currentCostMicros == const $CopyWithPlaceholder()
          ? _value.currentCostMicros
          // ignore: cast_nullable_to_non_nullable
          : currentCostMicros as int,
      currentTokens: currentTokens == const $CopyWithPlaceholder()
          ? _value.currentTokens
          // ignore: cast_nullable_to_non_nullable
          : currentTokens as int,
      activeTaskCount: activeTaskCount == const $CopyWithPlaceholder()
          ? _value.activeTaskCount
          // ignore: cast_nullable_to_non_nullable
          : activeTaskCount as int,
      totalTaskCount: totalTaskCount == const $CopyWithPlaceholder()
          ? _value.totalTaskCount
          // ignore: cast_nullable_to_non_nullable
          : totalTaskCount as int,
      currentTasks: currentTasks == const $CopyWithPlaceholder()
          ? _value.currentTasks
          // ignore: cast_nullable_to_non_nullable
          : currentTasks as List<DeviceTaskSummary>,
      dailySeries: dailySeries == const $CopyWithPlaceholder()
          ? _value.dailySeries
          // ignore: cast_nullable_to_non_nullable
          : dailySeries as List<DeviceDailyMetricPoint>,
      history: history == const $CopyWithPlaceholder()
          ? _value.history
          // ignore: cast_nullable_to_non_nullable
          : history as List<DeviceHistoryEvent>,
    );
  }
}

extension $DeviceDetailsResponseCopyWith on DeviceDetailsResponse {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceDetailsResponse.copyWith(...)` or like so:`instanceOfDeviceDetailsResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceDetailsResponseCWProxy get copyWith =>
      _$DeviceDetailsResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceDetailsResponse _$DeviceDetailsResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'DeviceDetailsResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'device',
        'current_period_start',
        'current_period_end',
        'current_cost_cents',
        'current_cost_micros',
        'current_tokens',
        'active_task_count',
        'total_task_count',
        'current_tasks',
        'daily_series',
        'history',
      ],
    );
    final val = DeviceDetailsResponse(
      device: $checkedConvert(
        'device',
        (v) => Device.fromJson(v as Map<String, dynamic>),
      ),
      currentPeriodStart: $checkedConvert(
        'current_period_start',
        (v) => DateTime.parse(v as String),
      ),
      currentPeriodEnd: $checkedConvert(
        'current_period_end',
        (v) => DateTime.parse(v as String),
      ),
      currentCostCents: $checkedConvert(
        'current_cost_cents',
        (v) => (v as num).toInt(),
      ),
      currentCostMicros: $checkedConvert(
        'current_cost_micros',
        (v) => (v as num).toInt(),
      ),
      currentTokens: $checkedConvert(
        'current_tokens',
        (v) => (v as num).toInt(),
      ),
      activeTaskCount: $checkedConvert(
        'active_task_count',
        (v) => (v as num).toInt(),
      ),
      totalTaskCount: $checkedConvert(
        'total_task_count',
        (v) => (v as num).toInt(),
      ),
      currentTasks: $checkedConvert(
        'current_tasks',
        (v) => (v as List<dynamic>)
            .map((e) => DeviceTaskSummary.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      dailySeries: $checkedConvert(
        'daily_series',
        (v) => (v as List<dynamic>)
            .map(
              (e) => DeviceDailyMetricPoint.fromJson(e as Map<String, dynamic>),
            )
            .toList(),
      ),
      history: $checkedConvert(
        'history',
        (v) => (v as List<dynamic>)
            .map((e) => DeviceHistoryEvent.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'currentPeriodStart': 'current_period_start',
    'currentPeriodEnd': 'current_period_end',
    'currentCostCents': 'current_cost_cents',
    'currentCostMicros': 'current_cost_micros',
    'currentTokens': 'current_tokens',
    'activeTaskCount': 'active_task_count',
    'totalTaskCount': 'total_task_count',
    'currentTasks': 'current_tasks',
    'dailySeries': 'daily_series',
  },
);

Map<String, dynamic> _$DeviceDetailsResponseToJson(
  DeviceDetailsResponse instance,
) => <String, dynamic>{
  'device': instance.device.toJson(),
  'current_period_start': instance.currentPeriodStart.toIso8601String(),
  'current_period_end': instance.currentPeriodEnd.toIso8601String(),
  'current_cost_cents': instance.currentCostCents,
  'current_cost_micros': instance.currentCostMicros,
  'current_tokens': instance.currentTokens,
  'active_task_count': instance.activeTaskCount,
  'total_task_count': instance.totalTaskCount,
  'current_tasks': instance.currentTasks.map((e) => e.toJson()).toList(),
  'daily_series': instance.dailySeries.map((e) => e.toJson()).toList(),
  'history': instance.history.map((e) => e.toJson()).toList(),
};
