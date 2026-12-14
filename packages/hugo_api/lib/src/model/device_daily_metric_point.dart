//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device_daily_metric_point.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DeviceDailyMetricPoint {
  /// Returns a new [DeviceDailyMetricPoint] instance.
  DeviceDailyMetricPoint({

    required  this.date,

    required  this.costCents,

    required  this.tokens,

    required  this.taskCount,

    required  this.errorCount,
  });

      /// UTC date (`YYYY-MM-DD`).
  @JsonKey(
    
    name: r'date',
    required: true,
    includeIfNull: false,
  )


  final String date;



          // minimum: 0
  @JsonKey(
    
    name: r'cost_cents',
    required: true,
    includeIfNull: false,
  )


  final int costCents;



          // minimum: 0
  @JsonKey(
    
    name: r'tokens',
    required: true,
    includeIfNull: false,
  )


  final int tokens;



          // minimum: 0
  @JsonKey(
    
    name: r'task_count',
    required: true,
    includeIfNull: false,
  )


  final int taskCount;



          // minimum: 0
  @JsonKey(
    
    name: r'error_count',
    required: true,
    includeIfNull: false,
  )


  final int errorCount;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DeviceDailyMetricPoint &&
      other.date == date &&
      other.costCents == costCents &&
      other.tokens == tokens &&
      other.taskCount == taskCount &&
      other.errorCount == errorCount;

    @override
    int get hashCode =>
        date.hashCode +
        costCents.hashCode +
        tokens.hashCode +
        taskCount.hashCode +
        errorCount.hashCode;

  factory DeviceDailyMetricPoint.fromJson(Map<String, dynamic> json) => _$DeviceDailyMetricPointFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceDailyMetricPointToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

