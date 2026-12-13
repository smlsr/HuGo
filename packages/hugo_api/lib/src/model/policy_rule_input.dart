//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'policy_rule_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PolicyRuleInput {
  /// Returns a new [PolicyRuleInput] instance.
  PolicyRuleInput({

     this.id,

     this.scope,

     this.ruleId,

     this.whenCel,

     this.then,

     this.reason,

     this.grantedOnKindCard,

     this.baseVersion,

     this.version,
  });

      /// Existing policy rule ULID (optional; generated server-side when omitted).
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Rule precedence scope (`org`, `user`, `conversation`, `plugin`, or `default`; aliases `account`, `personal` normalized).
  @JsonKey(
    
    name: r'scope',
    required: false,
    includeIfNull: false,
  )


  final String? scope;



      /// Human-readable rule identifier unique within `(account_id, scope)`.
  @JsonKey(
    
    name: r'rule_id',
    required: false,
    includeIfNull: false,
  )


  final String? ruleId;



      /// Boolean CEL expression evaluated against `action`.
  @JsonKey(
    
    name: r'when_cel',
    required: false,
    includeIfNull: false,
  )


  final String? whenCel;



      /// Policy outcome (`allow`, `ask`, `block`, or `deny`).
  @JsonKey(
    
    name: r'then',
    required: false,
    includeIfNull: false,
  )


  final String? then;



      /// Optional explanation surfaced on audit events and UI cards.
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



      /// Expected current version for optimistic concurrency control (`0` requires a new rule).
  @JsonKey(
    
    name: r'base_version',
    required: false,
    includeIfNull: false,
  )


  final int? baseVersion;



      /// Optional optimistic concurrency version alias when `base_version` is omitted.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PolicyRuleInput &&
      other.id == id &&
      other.scope == scope &&
      other.ruleId == ruleId &&
      other.whenCel == whenCel &&
      other.then == then &&
      other.reason == reason &&
      other.grantedOnKindCard == grantedOnKindCard &&
      other.baseVersion == baseVersion &&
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
        baseVersion.hashCode +
        version.hashCode;

  factory PolicyRuleInput.fromJson(Map<String, dynamic> json) => _$PolicyRuleInputFromJson(json);

  Map<String, dynamic> toJson() => _$PolicyRuleInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

