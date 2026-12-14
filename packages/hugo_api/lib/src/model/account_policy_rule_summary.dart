//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'account_policy_rule_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AccountPolicyRuleSummary {
  /// Returns a new [AccountPolicyRuleSummary] instance.
  AccountPolicyRuleSummary({

    required  this.id,

    required  this.scope,

    required  this.ruleId,

    required  this.whenCel,

    required  this.then,

     this.reason,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final String scope;



  @JsonKey(
    
    name: r'rule_id',
    required: true,
    includeIfNull: false,
  )


  final String ruleId;



  @JsonKey(
    
    name: r'when_cel',
    required: true,
    includeIfNull: false,
  )


  final String whenCel;



  @JsonKey(
    
    name: r'then',
    required: true,
    includeIfNull: false,
  )


  final String then;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AccountPolicyRuleSummary &&
      other.id == id &&
      other.scope == scope &&
      other.ruleId == ruleId &&
      other.whenCel == whenCel &&
      other.then == then &&
      other.reason == reason;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        ruleId.hashCode +
        whenCel.hashCode +
        then.hashCode +
        reason.hashCode;

  factory AccountPolicyRuleSummary.fromJson(Map<String, dynamic> json) => _$AccountPolicyRuleSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$AccountPolicyRuleSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

