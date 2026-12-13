//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'balance.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Balance {
  /// Returns a new [Balance] instance.
  Balance({

    required  this.balanceMicros,

    required  this.reservedMicros,

    required  this.availableMicros,

    required  this.currency,

     this.updatedAt,

     this.monthlyCloudSpendMicros,

     this.monthlyLimitMicros,

     this.alertThresholdPct,

     this.hardStopEnabled,
  });

      /// Total prepaid credit balance in micro-dollars (`1,000,000 = $1.00 USD`).
  @JsonKey(
    
    name: r'balance_micros',
    required: true,
    includeIfNull: false,
  )


  final int balanceMicros;



      /// Credit currently reserved for in-flight platform-managed inference/resource requests.
          // minimum: 0
  @JsonKey(
    
    name: r'reserved_micros',
    required: true,
    includeIfNull: false,
  )


  final int reservedMicros;



      /// Spendable credit (`max(0, balance_micros - reserved_micros)`).
          // minimum: 0
  @JsonKey(
    
    name: r'available_micros',
    required: true,
    includeIfNull: false,
  )


  final int availableMicros;



      /// ISO 4217 lowercase currency code (default `usd`).
  @JsonKey(
    
    name: r'currency',
    required: true,
    includeIfNull: false,
  )


  final String currency;



      /// Timestamp of the most recent balance mutation.
  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



      /// Current calendar-month HUGO Cloud (`hosted_by=hugo_cloud`) billed spend in micro-dollars.
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_cloud_spend_micros',
    required: false,
    includeIfNull: false,
  )


  final int? monthlyCloudSpendMicros;



      /// Active account-default monthly HUGO Cloud spend limit in micro-dollars when configured.
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_limit_micros',
    required: false,
    includeIfNull: false,
  )


  final int? monthlyLimitMicros;



      /// Soft-alert threshold percentage for the active account-default monthly budget.
          // minimum: 1
          // maximum: 100
  @JsonKey(
    
    name: r'alert_threshold_pct',
    required: false,
    includeIfNull: false,
  )


  final int? alertThresholdPct;



      /// Whether the active account-default monthly budget enforces HTTP 402 hard stops on `hugo_cloud` calls.
  @JsonKey(
    
    name: r'hard_stop_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? hardStopEnabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Balance &&
      other.balanceMicros == balanceMicros &&
      other.reservedMicros == reservedMicros &&
      other.availableMicros == availableMicros &&
      other.currency == currency &&
      other.updatedAt == updatedAt &&
      other.monthlyCloudSpendMicros == monthlyCloudSpendMicros &&
      other.monthlyLimitMicros == monthlyLimitMicros &&
      other.alertThresholdPct == alertThresholdPct &&
      other.hardStopEnabled == hardStopEnabled;

    @override
    int get hashCode =>
        balanceMicros.hashCode +
        reservedMicros.hashCode +
        availableMicros.hashCode +
        currency.hashCode +
        updatedAt.hashCode +
        monthlyCloudSpendMicros.hashCode +
        monthlyLimitMicros.hashCode +
        alertThresholdPct.hashCode +
        hardStopEnabled.hashCode;

  factory Balance.fromJson(Map<String, dynamic> json) => _$BalanceFromJson(json);

  Map<String, dynamic> toJson() => _$BalanceToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

