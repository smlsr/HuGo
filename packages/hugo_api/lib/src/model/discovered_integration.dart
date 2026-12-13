//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'discovered_integration.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class DiscoveredIntegration {
  /// Returns a new [DiscoveredIntegration] instance.
  DiscoveredIntegration({

    required  this.id,

     this.botId,

    required  this.domain,

    required  this.connectorKind,

     this.endpointUrl,

    required  this.trustTier,

     this.discoverySource,

    required  this.status,

     this.metadata,

     this.discoveredAt,

     this.expiresAt,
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
    
    name: r'connector_kind',
    required: true,
    includeIfNull: false,
  )


  final String connectorKind;



  @JsonKey(
    
    name: r'endpoint_url',
    required: false,
    includeIfNull: false,
  )


  final String? endpointUrl;



  @JsonKey(
    
    name: r'trust_tier',
    required: true,
    includeIfNull: false,
  )


  final String trustTier;



  @JsonKey(
    
    name: r'discovery_source',
    required: false,
    includeIfNull: false,
  )


  final String? discoverySource;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final DiscoveredIntegrationStatusEnum status;



  @JsonKey(
    
    name: r'metadata',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? metadata;



  @JsonKey(
    
    name: r'discovered_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? discoveredAt;



  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is DiscoveredIntegration &&
      other.id == id &&
      other.botId == botId &&
      other.domain == domain &&
      other.connectorKind == connectorKind &&
      other.endpointUrl == endpointUrl &&
      other.trustTier == trustTier &&
      other.discoverySource == discoverySource &&
      other.status == status &&
      other.metadata == metadata &&
      other.discoveredAt == discoveredAt &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        domain.hashCode +
        connectorKind.hashCode +
        endpointUrl.hashCode +
        trustTier.hashCode +
        discoverySource.hashCode +
        status.hashCode +
        metadata.hashCode +
        discoveredAt.hashCode +
        expiresAt.hashCode;

  factory DiscoveredIntegration.fromJson(Map<String, dynamic> json) => _$DiscoveredIntegrationFromJson(json);

  Map<String, dynamic> toJson() => _$DiscoveredIntegrationToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum DiscoveredIntegrationStatusEnum {
@JsonValue(r'discovered')
discovered(r'discovered'),
@JsonValue(r'approved')
approved(r'approved'),
@JsonValue(r'denied')
denied(r'denied'),
@JsonValue(r'installed')
installed(r'installed');

const DiscoveredIntegrationStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


