//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_audit_event.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformAuditEvent {
  /// Returns a new [PlatformAuditEvent] instance.
  PlatformAuditEvent({

    required  this.id,

    required  this.at,

    required  this.scope,

     this.accountId,

    required  this.actor,

    required  this.action,

     this.resourceType,

     this.resourceId,

    required  this.outcome,

     this.reason,

     this.requestId,

     this.ipAddress,

     this.botId,

     this.runId,

     this.ruleId,

     this.metadata,

    required  this.hashPrev,

    required  this.hash,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'at',
    required: true,
    includeIfNull: false,
  )


  final DateTime at;



  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final PlatformAuditEventScopeEnum scope;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'actor',
    required: true,
    includeIfNull: false,
  )


  final String actor;



  @JsonKey(
    
    name: r'action',
    required: true,
    includeIfNull: false,
  )


  final String action;



  @JsonKey(
    
    name: r'resource_type',
    required: false,
    includeIfNull: false,
  )


  final String? resourceType;



  @JsonKey(
    
    name: r'resource_id',
    required: false,
    includeIfNull: false,
  )


  final String? resourceId;



  @JsonKey(
    
    name: r'outcome',
    required: true,
    includeIfNull: false,
  )


  final String outcome;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'request_id',
    required: false,
    includeIfNull: false,
  )


  final String? requestId;



  @JsonKey(
    
    name: r'ip_address',
    required: false,
    includeIfNull: false,
  )


  final String? ipAddress;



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
    
    name: r'rule_id',
    required: false,
    includeIfNull: false,
  )


  final String? ruleId;



  @JsonKey(
    
    name: r'metadata',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? metadata;



  @JsonKey(
    
    name: r'hash_prev',
    required: true,
    includeIfNull: false,
  )


  final String hashPrev;



  @JsonKey(
    
    name: r'hash',
    required: true,
    includeIfNull: false,
  )


  final String hash;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformAuditEvent &&
      other.id == id &&
      other.at == at &&
      other.scope == scope &&
      other.accountId == accountId &&
      other.actor == actor &&
      other.action == action &&
      other.resourceType == resourceType &&
      other.resourceId == resourceId &&
      other.outcome == outcome &&
      other.reason == reason &&
      other.requestId == requestId &&
      other.ipAddress == ipAddress &&
      other.botId == botId &&
      other.runId == runId &&
      other.ruleId == ruleId &&
      other.metadata == metadata &&
      other.hashPrev == hashPrev &&
      other.hash == hash;

    @override
    int get hashCode =>
        id.hashCode +
        at.hashCode +
        scope.hashCode +
        accountId.hashCode +
        actor.hashCode +
        action.hashCode +
        resourceType.hashCode +
        resourceId.hashCode +
        outcome.hashCode +
        reason.hashCode +
        requestId.hashCode +
        ipAddress.hashCode +
        botId.hashCode +
        runId.hashCode +
        ruleId.hashCode +
        metadata.hashCode +
        hashPrev.hashCode +
        hash.hashCode;

  factory PlatformAuditEvent.fromJson(Map<String, dynamic> json) => _$PlatformAuditEventFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformAuditEventToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformAuditEventScopeEnum {
@JsonValue(r'platform')
platform(r'platform'),
@JsonValue(r'org')
org(r'org');

const PlatformAuditEventScopeEnum(this.value);

final String value;

@override
String toString() => value;
}


