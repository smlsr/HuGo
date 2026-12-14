//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/per_user_budget_config.dart';
import 'package:hugo_api/src/model/per_user_budget_member_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'per_user_budget_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PerUserBudgetResponse {
  /// Returns a new [PerUserBudgetResponse] instance.
  PerUserBudgetResponse({

    required  this.accountId,

    required  this.period,

    required  this.config,

    required  this.members,
  });

  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



      /// Billing period formatted as `YYYY-MM` (UTC).
  @JsonKey(
    
    name: r'period',
    required: true,
    includeIfNull: false,
  )


  final String period;



  @JsonKey(
    
    name: r'config',
    required: true,
    includeIfNull: false,
  )


  final PerUserBudgetConfig config;



  @JsonKey(
    
    name: r'members',
    required: true,
    includeIfNull: false,
  )


  final List<PerUserBudgetMemberStatus> members;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PerUserBudgetResponse &&
      other.accountId == accountId &&
      other.period == period &&
      other.config == config &&
      other.members == members;

    @override
    int get hashCode =>
        accountId.hashCode +
        period.hashCode +
        config.hashCode +
        members.hashCode;

  factory PerUserBudgetResponse.fromJson(Map<String, dynamic> json) => _$PerUserBudgetResponseFromJson(json);

  Map<String, dynamic> toJson() => _$PerUserBudgetResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

