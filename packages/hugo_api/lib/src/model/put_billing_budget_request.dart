//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_billing_budget_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutBillingBudgetRequest {
  /// Returns a new [PutBillingBudgetRequest] instance.
  PutBillingBudgetRequest({

     this.botId,

    required  this.monthlyLimitMicros,

     this.alertThresholdPct,

     this.hardStopEnabled,

     this.baseVersion,

     this.version,
  });

      /// Optional bot ULID for a per-bot override; omit to manage the account default budget.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// Monthly HUGO Cloud spend cap in micro-dollars.
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_limit_micros',
    required: true,
    includeIfNull: false,
  )


  final int monthlyLimitMicros;



      /// Percentage of `monthly_limit_micros` that triggers `usage.budget.threshold` once per month (defaults to 80).
          // minimum: 1
          // maximum: 100
  @JsonKey(
    
    name: r'alert_threshold_pct',
    required: false,
    includeIfNull: false,
  )


  final int? alertThresholdPct;



      /// When true, `hugo_cloud` calls exceeding `monthly_limit_micros` return HTTP 402 `budget_exceeded` (BYOK/local calls are never blocked).
  @JsonKey(
    
    name: r'hard_stop_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? hardStopEnabled;



      /// Expected current version for optimistic concurrency (`0` creates a new budget; mismatch returns `409 conflict`).
          // minimum: 0
  @JsonKey(
    
    name: r'base_version',
    required: false,
    includeIfNull: false,
  )


  final int? baseVersion;



      /// Accepted alias for `base_version` when updating an existing budget.
          // minimum: 0
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutBillingBudgetRequest &&
      other.botId == botId &&
      other.monthlyLimitMicros == monthlyLimitMicros &&
      other.alertThresholdPct == alertThresholdPct &&
      other.hardStopEnabled == hardStopEnabled &&
      other.baseVersion == baseVersion &&
      other.version == version;

    @override
    int get hashCode =>
        botId.hashCode +
        monthlyLimitMicros.hashCode +
        alertThresholdPct.hashCode +
        hardStopEnabled.hashCode +
        baseVersion.hashCode +
        version.hashCode;

  factory PutBillingBudgetRequest.fromJson(Map<String, dynamic> json) => _$PutBillingBudgetRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutBillingBudgetRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

