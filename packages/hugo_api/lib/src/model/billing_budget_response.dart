//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/usage_budget.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'billing_budget_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BillingBudgetResponse {
  /// Returns a new [BillingBudgetResponse] instance.
  BillingBudgetResponse({

    required  this.period,

    required  this.monthlyCloudSpendMicros,

     this.budget,

    required  this.items,
  });

      /// Active calendar billing month (`YYYY-MM` UTC).
  @JsonKey(
    
    name: r'period',
    required: true,
    includeIfNull: false,
  )


  final String period;



      /// Current calendar-month `hugo_cloud` billed spend in micro-dollars for the queried scope.
          // minimum: 0
  @JsonKey(
    
    name: r'monthly_cloud_spend_micros',
    required: true,
    includeIfNull: false,
  )


  final int monthlyCloudSpendMicros;



  @JsonKey(
    
    name: r'budget',
    required: false,
    includeIfNull: false,
  )


  final UsageBudget? budget;



  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<UsageBudget> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BillingBudgetResponse &&
      other.period == period &&
      other.monthlyCloudSpendMicros == monthlyCloudSpendMicros &&
      other.budget == budget &&
      other.items == items;

    @override
    int get hashCode =>
        period.hashCode +
        monthlyCloudSpendMicros.hashCode +
        budget.hashCode +
        items.hashCode;

  factory BillingBudgetResponse.fromJson(Map<String, dynamic> json) => _$BillingBudgetResponseFromJson(json);

  Map<String, dynamic> toJson() => _$BillingBudgetResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

