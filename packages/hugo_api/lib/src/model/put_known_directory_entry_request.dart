//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_known_directory_entry_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutKnownDirectoryEntryRequest {
  /// Returns a new [PutKnownDirectoryEntryRequest] instance.
  PutKnownDirectoryEntryRequest({

     this.domainPattern,

     this.vendorName,

     this.connectorKind,

     this.endpointUrl,

     this.transport,

     this.authMethod,

     this.trustTier,

     this.capabilities,

     this.signature,
  });

  @JsonKey(
    
    name: r'domain_pattern',
    required: false,
    includeIfNull: false,
  )


  final String? domainPattern;



  @JsonKey(
    
    name: r'vendor_name',
    required: false,
    includeIfNull: false,
  )


  final String? vendorName;



  @JsonKey(
    
    name: r'connector_kind',
    required: false,
    includeIfNull: false,
  )


  final String? connectorKind;



  @JsonKey(
    
    name: r'endpoint_url',
    required: false,
    includeIfNull: false,
  )


  final String? endpointUrl;



  @JsonKey(
    
    name: r'transport',
    required: false,
    includeIfNull: false,
  )


  final String? transport;



  @JsonKey(
    
    name: r'auth_method',
    required: false,
    includeIfNull: false,
  )


  final String? authMethod;



  @JsonKey(
    
    name: r'trust_tier',
    required: false,
    includeIfNull: false,
  )


  final String? trustTier;



  @JsonKey(
    
    name: r'capabilities',
    required: false,
    includeIfNull: false,
  )


  final List<String>? capabilities;



  @JsonKey(
    
    name: r'signature',
    required: false,
    includeIfNull: false,
  )


  final String? signature;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutKnownDirectoryEntryRequest &&
      other.domainPattern == domainPattern &&
      other.vendorName == vendorName &&
      other.connectorKind == connectorKind &&
      other.endpointUrl == endpointUrl &&
      other.transport == transport &&
      other.authMethod == authMethod &&
      other.trustTier == trustTier &&
      other.capabilities == capabilities &&
      other.signature == signature;

    @override
    int get hashCode =>
        domainPattern.hashCode +
        vendorName.hashCode +
        connectorKind.hashCode +
        endpointUrl.hashCode +
        transport.hashCode +
        authMethod.hashCode +
        trustTier.hashCode +
        capabilities.hashCode +
        signature.hashCode;

  factory PutKnownDirectoryEntryRequest.fromJson(Map<String, dynamic> json) => _$PutKnownDirectoryEntryRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutKnownDirectoryEntryRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

