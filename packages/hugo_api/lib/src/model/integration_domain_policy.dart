//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'integration_domain_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class IntegrationDomainPolicy {
  /// Returns a new [IntegrationDomainPolicy] instance.
  IntegrationDomainPolicy({

    required  this.id,

     this.botId,

    required  this.domain,

    required  this.routingMode,

     this.deniedConnectors,

     this.approvedConnectors,

     this.reason,

     this.updatedBy,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'domain',
    required: true,
    includeIfNull: false,
  )


  final String domain;



  @JsonKey(
    
    name: r'routing_mode',
    required: true,
    includeIfNull: false,
  )


  final IntegrationDomainPolicyRoutingModeEnum routingMode;



  @JsonKey(
    
    name: r'denied_connectors',
    required: false,
    includeIfNull: false,
  )


  final List<String>? deniedConnectors;



  @JsonKey(
    
    name: r'approved_connectors',
    required: false,
    includeIfNull: false,
  )


  final List<String>? approvedConnectors;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is IntegrationDomainPolicy &&
      other.id == id &&
      other.botId == botId &&
      other.domain == domain &&
      other.routingMode == routingMode &&
      other.deniedConnectors == deniedConnectors &&
      other.approvedConnectors == approvedConnectors &&
      other.reason == reason &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        domain.hashCode +
        routingMode.hashCode +
        deniedConnectors.hashCode +
        approvedConnectors.hashCode +
        reason.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode;

  factory IntegrationDomainPolicy.fromJson(Map<String, dynamic> json) => _$IntegrationDomainPolicyFromJson(json);

  Map<String, dynamic> toJson() => _$IntegrationDomainPolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum IntegrationDomainPolicyRoutingModeEnum {
@JsonValue(r'digital_preferred')
digitalPreferred(r'digital_preferred'),
@JsonValue(r'ask_on_discover')
askOnDiscover(r'ask_on_discover'),
@JsonValue(r'force_browser')
forceBrowser(r'force_browser'),
@JsonValue(r'digital_only')
digitalOnly(r'digital_only');

const IntegrationDomainPolicyRoutingModeEnum(this.value);

final String value;

@override
String toString() => value;
}


