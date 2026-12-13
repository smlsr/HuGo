//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'known_connector_directory_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class KnownConnectorDirectoryEntry {
  /// Returns a new [KnownConnectorDirectoryEntry] instance.
  KnownConnectorDirectoryEntry({

    required  this.id,

    required  this.domain,

    required  this.vendorName,

    required  this.connectorKind,

     this.endpointUrl,

    required  this.trustTier,

     this.authMethods,

     this.capabilities,

     this.docsUrl,

     this.templateId,

     this.verifiedAt,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'domain',
    required: true,
    includeIfNull: false,
  )


  final String domain;



  @JsonKey(
    
    name: r'vendor_name',
    required: true,
    includeIfNull: false,
  )


  final String vendorName;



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
    
    name: r'auth_methods',
    required: false,
    includeIfNull: false,
  )


  final List<String>? authMethods;



  @JsonKey(
    
    name: r'capabilities',
    required: false,
    includeIfNull: false,
  )


  final List<String>? capabilities;



  @JsonKey(
    
    name: r'docs_url',
    required: false,
    includeIfNull: false,
  )


  final String? docsUrl;



  @JsonKey(
    
    name: r'template_id',
    required: false,
    includeIfNull: false,
  )


  final String? templateId;



  @JsonKey(
    
    name: r'verified_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? verifiedAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is KnownConnectorDirectoryEntry &&
      other.id == id &&
      other.domain == domain &&
      other.vendorName == vendorName &&
      other.connectorKind == connectorKind &&
      other.endpointUrl == endpointUrl &&
      other.trustTier == trustTier &&
      other.authMethods == authMethods &&
      other.capabilities == capabilities &&
      other.docsUrl == docsUrl &&
      other.templateId == templateId &&
      other.verifiedAt == verifiedAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        domain.hashCode +
        vendorName.hashCode +
        connectorKind.hashCode +
        endpointUrl.hashCode +
        trustTier.hashCode +
        authMethods.hashCode +
        capabilities.hashCode +
        docsUrl.hashCode +
        templateId.hashCode +
        verifiedAt.hashCode +
        updatedAt.hashCode;

  factory KnownConnectorDirectoryEntry.fromJson(Map<String, dynamic> json) => _$KnownConnectorDirectoryEntryFromJson(json);

  Map<String, dynamic> toJson() => _$KnownConnectorDirectoryEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

