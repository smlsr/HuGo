//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/policy_rule_input.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'policy_rules_put_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PolicyRulesPutInput {
  /// Returns a new [PolicyRulesPutInput] instance.
  PolicyRulesPutInput({

     this.id,

     this.scope,

     this.ruleId,

     this.whenCel,

     this.then,

     this.reason,

     this.grantedOnKindCard,

     this.baseVersion,

     this.version,

     this.deviceId,

     this.rules,

     this.deleteIds,
  });

      /// Policy rule ULID for single-rule upsert (optional; generated when omitted).
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Rule precedence scope (`org`, `user`, `conversation`, `plugin`, or `default`).
  @JsonKey(
    
    name: r'scope',
    required: false,
    includeIfNull: false,
  )


  final String? scope;



      /// Human-readable rule identifier for single-rule upsert.
  @JsonKey(
    
    name: r'rule_id',
    required: false,
    includeIfNull: false,
  )


  final String? ruleId;



      /// Boolean CEL expression for single-rule upsert.
  @JsonKey(
    
    name: r'when_cel',
    required: false,
    includeIfNull: false,
  )


  final String? whenCel;



      /// Policy outcome (`allow`, `ask`, `block`, or `deny`) for single-rule upsert.
  @JsonKey(
    
    name: r'then',
    required: false,
    includeIfNull: false,
  )


  final String? then;



      /// Optional explanation for single-rule upsert.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Whether the rule was granted on an always-ask action-kind card.
  @JsonKey(
    
    name: r'granted_on_kind_card',
    required: false,
    includeIfNull: false,
  )


  final bool? grantedOnKindCard;



      /// Expected version for optimistic compare-and-swap on single-rule upsert (`0` requires a new row).
  @JsonKey(
    
    name: r'base_version',
    required: false,
    includeIfNull: false,
  )


  final int? baseVersion;



      /// Optional expected version alias for single-rule upsert.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



      /// Optional paired device ULID to receive the queued `policy.put` sync command (defaults to all active account devices).
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Batch of policy rules to upsert atomically in one transaction.
  @JsonKey(
    
    name: r'rules',
    required: false,
    includeIfNull: false,
  )


  final List<PolicyRuleInput>? rules;



      /// Optional list of policy rule ULIDs to delete atomically in the same transaction.
  @JsonKey(
    
    name: r'delete_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? deleteIds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PolicyRulesPutInput &&
      other.id == id &&
      other.scope == scope &&
      other.ruleId == ruleId &&
      other.whenCel == whenCel &&
      other.then == then &&
      other.reason == reason &&
      other.grantedOnKindCard == grantedOnKindCard &&
      other.baseVersion == baseVersion &&
      other.version == version &&
      other.deviceId == deviceId &&
      other.rules == rules &&
      other.deleteIds == deleteIds;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        ruleId.hashCode +
        whenCel.hashCode +
        then.hashCode +
        reason.hashCode +
        grantedOnKindCard.hashCode +
        baseVersion.hashCode +
        version.hashCode +
        deviceId.hashCode +
        rules.hashCode +
        deleteIds.hashCode;

  factory PolicyRulesPutInput.fromJson(Map<String, dynamic> json) => _$PolicyRulesPutInputFromJson(json);

  Map<String, dynamic> toJson() => _$PolicyRulesPutInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

