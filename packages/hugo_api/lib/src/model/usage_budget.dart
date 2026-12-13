//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'usage_budget.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UsageBudget {
  /// Returns a new [UsageBudget] instance.
  UsageBudget({

    required  this.id,

     this.botId,

    required  this.monthlyLimitMicros,

    required  this.alertThresholdPct,

    required  this.hardStopEnabled,

     this.lastAlertPeriod,

    required  this.version,

    required  this.updatedAt,

    required  this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Scoped bot ULID when this budget is a per-bot override; omitted for the account default budget.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



          // minimum: 0
  @JsonKey(
    
    name: r'monthly_limit_micros',
    required: true,
    includeIfNull: false,
  )


  final int monthlyLimitMicros;



          // minimum: 1
          // maximum: 100
  @JsonKey(
    
    name: r'alert_threshold_pct',
    required: true,
    includeIfNull: false,
  )


  final int alertThresholdPct;



  @JsonKey(
    
    name: r'hard_stop_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool hardStopEnabled;



      /// Most recent `YYYY-MM` period for which `usage.budget.threshold` was emitted.
  @JsonKey(
    
    name: r'last_alert_period',
    required: false,
    includeIfNull: false,
  )


  final String? lastAlertPeriod;



      /// Optimistic concurrency version incremented on every update.
          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UsageBudget &&
      other.id == id &&
      other.botId == botId &&
      other.monthlyLimitMicros == monthlyLimitMicros &&
      other.alertThresholdPct == alertThresholdPct &&
      other.hardStopEnabled == hardStopEnabled &&
      other.lastAlertPeriod == lastAlertPeriod &&
      other.version == version &&
      other.updatedAt == updatedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        monthlyLimitMicros.hashCode +
        alertThresholdPct.hashCode +
        hardStopEnabled.hashCode +
        lastAlertPeriod.hashCode +
        version.hashCode +
        updatedAt.hashCode +
        createdAt.hashCode;

  factory UsageBudget.fromJson(Map<String, dynamic> json) => _$UsageBudgetFromJson(json);

  Map<String, dynamic> toJson() => _$UsageBudgetToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

