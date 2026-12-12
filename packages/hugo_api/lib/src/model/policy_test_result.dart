//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/policy_rule.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'policy_test_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PolicyTestResult {
  /// Returns a new [PolicyTestResult] instance.
  PolicyTestResult({

     this.id,

     this.scope,

     this.ruleId,

     this.whenCel,

     this.then,

     this.reason,

     this.grantedOnKindCard,

     this.version,

     this.outcome,

     this.step,

     this.matchedRuleId,

     this.matchedRule,

     this.evaluatedRules,

     this.tainted,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'scope',
    required: false,
    includeIfNull: false,
  )


  final String? scope;



  @JsonKey(
    
    name: r'rule_id',
    required: false,
    includeIfNull: false,
  )


  final String? ruleId;



  @JsonKey(
    
    name: r'when_cel',
    required: false,
    includeIfNull: false,
  )


  final String? whenCel;



  @JsonKey(
    
    name: r'then',
    required: false,
    includeIfNull: false,
  )


  final String? then;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'granted_on_kind_card',
    required: false,
    includeIfNull: false,
  )


  final bool? grantedOnKindCard;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



      /// Final five-step policy decision (`allow`, `ask`, or `deny`).
  @JsonKey(
    
    name: r'outcome',
    required: false,
    includeIfNull: false,
  )


  final String? outcome;



      /// Decision pipeline step that determined the outcome (`hard_block`, `kind`, `rule`, `taint`, or `mode`).
  @JsonKey(
    
    name: r'step',
    required: false,
    includeIfNull: false,
  )


  final String? step;



      /// Rule identifier of the matched policy rule, if any.
  @JsonKey(
    
    name: r'matched_rule_id',
    required: false,
    includeIfNull: false,
  )


  final String? matchedRuleId;



  @JsonKey(
    
    name: r'matched_rule',
    required: false,
    includeIfNull: false,
  )


  final PolicyRule? matchedRule;



      /// Number of compiled policy rules evaluated during the dry run.
  @JsonKey(
    
    name: r'evaluated_rules',
    required: false,
    includeIfNull: false,
  )


  final int? evaluatedRules;



      /// Whether taint escalation applied during evaluation.
  @JsonKey(
    
    name: r'tainted',
    required: false,
    includeIfNull: false,
  )


  final bool? tainted;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PolicyTestResult &&
      other.id == id &&
      other.scope == scope &&
      other.ruleId == ruleId &&
      other.whenCel == whenCel &&
      other.then == then &&
      other.reason == reason &&
      other.grantedOnKindCard == grantedOnKindCard &&
      other.version == version &&
      other.outcome == outcome &&
      other.step == step &&
      other.matchedRuleId == matchedRuleId &&
      other.matchedRule == matchedRule &&
      other.evaluatedRules == evaluatedRules &&
      other.tainted == tainted;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        ruleId.hashCode +
        whenCel.hashCode +
        then.hashCode +
        reason.hashCode +
        grantedOnKindCard.hashCode +
        version.hashCode +
        outcome.hashCode +
        step.hashCode +
        matchedRuleId.hashCode +
        matchedRule.hashCode +
        evaluatedRules.hashCode +
        tainted.hashCode;

  factory PolicyTestResult.fromJson(Map<String, dynamic> json) => _$PolicyTestResultFromJson(json);

  Map<String, dynamic> toJson() => _$PolicyTestResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

