//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'audit_event.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AuditEvent {
  /// Returns a new [AuditEvent] instance.
  AuditEvent({

     this.id,

     this.at,

     this.actor,

     this.botId,

     this.runId,

     this.action,

     this.kind,

     this.target,

     this.ruleId,

     this.outcome,

     this.hashPrev,

     this.hash,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? at;



  @JsonKey(
    
    name: r'actor',
    required: false,
    includeIfNull: false,
  )


  final String? actor;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'action',
    required: false,
    includeIfNull: false,
  )


  final String? action;



  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final String? kind;



  @JsonKey(
    
    name: r'target',
    required: false,
    includeIfNull: false,
  )


  final String? target;



  @JsonKey(
    
    name: r'rule_id',
    required: false,
    includeIfNull: false,
  )


  final String? ruleId;



  @JsonKey(
    
    name: r'outcome',
    required: false,
    includeIfNull: false,
  )


  final String? outcome;



  @JsonKey(
    
    name: r'hash_prev',
    required: false,
    includeIfNull: false,
  )


  final String? hashPrev;



  @JsonKey(
    
    name: r'hash',
    required: false,
    includeIfNull: false,
  )


  final String? hash;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AuditEvent &&
      other.id == id &&
      other.at == at &&
      other.actor == actor &&
      other.botId == botId &&
      other.runId == runId &&
      other.action == action &&
      other.kind == kind &&
      other.target == target &&
      other.ruleId == ruleId &&
      other.outcome == outcome &&
      other.hashPrev == hashPrev &&
      other.hash == hash;

    @override
    int get hashCode =>
        id.hashCode +
        at.hashCode +
        actor.hashCode +
        botId.hashCode +
        runId.hashCode +
        action.hashCode +
        kind.hashCode +
        target.hashCode +
        ruleId.hashCode +
        outcome.hashCode +
        hashPrev.hashCode +
        hash.hashCode;

  factory AuditEvent.fromJson(Map<String, dynamic> json) => _$AuditEventFromJson(json);

  Map<String, dynamic> toJson() => _$AuditEventToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

