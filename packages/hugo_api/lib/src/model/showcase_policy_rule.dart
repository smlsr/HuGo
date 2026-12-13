//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_policy_rule.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcasePolicyRule {
  /// Returns a new [ShowcasePolicyRule] instance.
  ShowcasePolicyRule({

    required  this.ruleId,

    required  this.bot,

    required  this.whenCel,

    required  this.then,

    required  this.reason,

     this.grantedOnKindCard,
  });

  @JsonKey(
    
    name: r'rule_id',
    required: true,
    includeIfNull: false,
  )


  final String ruleId;



  @JsonKey(
    
    name: r'bot',
    required: true,
    includeIfNull: false,
  )


  final String bot;



  @JsonKey(
    
    name: r'when_cel',
    required: true,
    includeIfNull: false,
  )


  final String whenCel;



      /// Templates may only tighten policy.
  @JsonKey(
    
    name: r'then',
    required: true,
    includeIfNull: false,
  )


  final String then;



  @JsonKey(
    
    name: r'reason',
    required: true,
    includeIfNull: false,
  )


  final String reason;



  @JsonKey(
    
    name: r'granted_on_kind_card',
    required: false,
    includeIfNull: false,
  )


  final bool? grantedOnKindCard;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcasePolicyRule &&
      other.ruleId == ruleId &&
      other.bot == bot &&
      other.whenCel == whenCel &&
      other.then == then &&
      other.reason == reason &&
      other.grantedOnKindCard == grantedOnKindCard;

    @override
    int get hashCode =>
        ruleId.hashCode +
        bot.hashCode +
        whenCel.hashCode +
        then.hashCode +
        reason.hashCode +
        grantedOnKindCard.hashCode;

  factory ShowcasePolicyRule.fromJson(Map<String, dynamic> json) => _$ShowcasePolicyRuleFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcasePolicyRuleToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

