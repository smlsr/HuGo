//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/device_daily_metric_point.dart';
import 'package:hugo_api/src/model/device.dart';
import 'package:hugo_api/src/model/device_history_event.dart';
import 'package:hugo_api/src/model/device_task_summary.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_details_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceDetailsResponse {
  /// Returns a new [DeviceDetailsResponse] instance.
  DeviceDetailsResponse({

    required  this.device,

    required  this.currentPeriodStart,

    required  this.currentPeriodEnd,

    required  this.currentCostCents,

    required  this.currentCostMicros,

    required  this.currentTokens,

    required  this.activeTaskCount,

    required  this.totalTaskCount,

    required  this.currentTasks,

    required  this.dailySeries,

    required  this.history,
  });

  @JsonKey(
    
    name: r'device',
    required: true,
    includeIfNull: false,
  )


  final Device device;



  @JsonKey(
    
    name: r'current_period_start',
    required: true,
    includeIfNull: false,
  )


  final DateTime currentPeriodStart;



  @JsonKey(
    
    name: r'current_period_end',
    required: true,
    includeIfNull: false,
  )


  final DateTime currentPeriodEnd;



          // minimum: 0
  @JsonKey(
    
    name: r'current_cost_cents',
    required: true,
    includeIfNull: false,
  )


  final int currentCostCents;



          // minimum: 0
  @JsonKey(
    
    name: r'current_cost_micros',
    required: true,
    includeIfNull: false,
  )


  final int currentCostMicros;



          // minimum: 0
  @JsonKey(
    
    name: r'current_tokens',
    required: true,
    includeIfNull: false,
  )


  final int currentTokens;



          // minimum: 0
  @JsonKey(
    
    name: r'active_task_count',
    required: true,
    includeIfNull: false,
  )


  final int activeTaskCount;



          // minimum: 0
  @JsonKey(
    
    name: r'total_task_count',
    required: true,
    includeIfNull: false,
  )


  final int totalTaskCount;



  @JsonKey(
    
    name: r'current_tasks',
    required: true,
    includeIfNull: false,
  )


  final List<DeviceTaskSummary> currentTasks;



  @JsonKey(
    
    name: r'daily_series',
    required: true,
    includeIfNull: false,
  )


  final List<DeviceDailyMetricPoint> dailySeries;



  @JsonKey(
    
    name: r'history',
    required: true,
    includeIfNull: false,
  )


  final List<DeviceHistoryEvent> history;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceDetailsResponse &&
      other.device == device &&
      other.currentPeriodStart == currentPeriodStart &&
      other.currentPeriodEnd == currentPeriodEnd &&
      other.currentCostCents == currentCostCents &&
      other.currentCostMicros == currentCostMicros &&
      other.currentTokens == currentTokens &&
      other.activeTaskCount == activeTaskCount &&
      other.totalTaskCount == totalTaskCount &&
      other.currentTasks == currentTasks &&
      other.dailySeries == dailySeries &&
      other.history == history;

    @override
    int get hashCode =>
        device.hashCode +
        currentPeriodStart.hashCode +
        currentPeriodEnd.hashCode +
        currentCostCents.hashCode +
        currentCostMicros.hashCode +
        currentTokens.hashCode +
        activeTaskCount.hashCode +
        totalTaskCount.hashCode +
        currentTasks.hashCode +
        dailySeries.hashCode +
        history.hashCode;

  factory DeviceDetailsResponse.fromJson(Map<String, dynamic> json) => _$DeviceDetailsResponseFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceDetailsResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

