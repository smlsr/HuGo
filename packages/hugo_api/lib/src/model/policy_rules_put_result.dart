//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/policy_rule.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'policy_rules_put_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PolicyRulesPutResult {
  /// Returns a new [PolicyRulesPutResult] instance.
  PolicyRulesPutResult({

     this.id,

     this.scope,

     this.ruleId,

     this.whenCel,

     this.then,

     this.reason,

     this.grantedOnKindCard,

     this.version,

     this.items,

     this.commandIds,

     this.queued,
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



      /// All policy rules saved by this request.
  @JsonKey(
    
    name: r'items',
    required: false,
    includeIfNull: false,
  )


  final List<PolicyRule>? items;



      /// Cloud-to-bot command IDs enqueued for paired devices (`config.changed` / `policy.put`).
  @JsonKey(
    
    name: r'command_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? commandIds;



      /// True when one or more device sync commands were queued for delivery.
  @JsonKey(
    
    name: r'queued',
    required: false,
    includeIfNull: false,
  )


  final bool? queued;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PolicyRulesPutResult &&
      other.id == id &&
      other.scope == scope &&
      other.ruleId == ruleId &&
      other.whenCel == whenCel &&
      other.then == then &&
      other.reason == reason &&
      other.grantedOnKindCard == grantedOnKindCard &&
      other.version == version &&
      other.items == items &&
      other.commandIds == commandIds &&
      other.queued == queued;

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
        items.hashCode +
        commandIds.hashCode +
        queued.hashCode;

  factory PolicyRulesPutResult.fromJson(Map<String, dynamic> json) => _$PolicyRulesPutResultFromJson(json);

  Map<String, dynamic> toJson() => _$PolicyRulesPutResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

