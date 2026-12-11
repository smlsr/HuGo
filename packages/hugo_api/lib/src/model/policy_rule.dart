//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'policy_rule.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PolicyRule {
  /// Returns a new [PolicyRule] instance.
  PolicyRule({

     this.id,

     this.scope,

     this.ruleId,

     this.whenCel,

     this.then,

     this.reason,

     this.grantedOnKindCard,

     this.version,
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





    @override
    bool operator ==(Object other) => identical(this, other) || other is PolicyRule &&
      other.id == id &&
      other.scope == scope &&
      other.ruleId == ruleId &&
      other.whenCel == whenCel &&
      other.then == then &&
      other.reason == reason &&
      other.grantedOnKindCard == grantedOnKindCard &&
      other.version == version;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        ruleId.hashCode +
        whenCel.hashCode +
        then.hashCode +
        reason.hashCode +
        grantedOnKindCard.hashCode +
        version.hashCode;

  factory PolicyRule.fromJson(Map<String, dynamic> json) => _$PolicyRuleFromJson(json);

  Map<String, dynamic> toJson() => _$PolicyRuleToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

