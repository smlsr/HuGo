//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'known_directory_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class KnownDirectoryEntry {
  /// Returns a new [KnownDirectoryEntry] instance.
  KnownDirectoryEntry({

    required  this.id,

    required  this.domainPattern,

    required  this.vendorName,

    required  this.connectorKind,

    required  this.endpointUrl,

    required  this.transport,

    required  this.authMethod,

    required  this.trustTier,

    required  this.capabilities,

    required  this.signature,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'domain_pattern',
    required: true,
    includeIfNull: false,
  )


  final String domainPattern;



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


  final KnownDirectoryEntryConnectorKindEnum connectorKind;



  @JsonKey(
    
    name: r'endpoint_url',
    required: true,
    includeIfNull: false,
  )


  final String endpointUrl;



  @JsonKey(
    
    name: r'transport',
    required: true,
    includeIfNull: false,
  )


  final KnownDirectoryEntryTransportEnum transport;



  @JsonKey(
    
    name: r'auth_method',
    required: true,
    includeIfNull: false,
  )


  final KnownDirectoryEntryAuthMethodEnum authMethod;



  @JsonKey(
    
    name: r'trust_tier',
    required: true,
    includeIfNull: false,
  )


  final KnownDirectoryEntryTrustTierEnum trustTier;



  @JsonKey(
    
    name: r'capabilities',
    required: true,
    includeIfNull: false,
  )


  final List<String> capabilities;



  @JsonKey(
    
    name: r'signature',
    required: true,
    includeIfNull: false,
  )


  final String signature;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is KnownDirectoryEntry &&
      other.id == id &&
      other.domainPattern == domainPattern &&
      other.vendorName == vendorName &&
      other.connectorKind == connectorKind &&
      other.endpointUrl == endpointUrl &&
      other.transport == transport &&
      other.authMethod == authMethod &&
      other.trustTier == trustTier &&
      other.capabilities == capabilities &&
      other.signature == signature &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        domainPattern.hashCode +
        vendorName.hashCode +
        connectorKind.hashCode +
        endpointUrl.hashCode +
        transport.hashCode +
        authMethod.hashCode +
        trustTier.hashCode +
        capabilities.hashCode +
        signature.hashCode +
        updatedAt.hashCode;

  factory KnownDirectoryEntry.fromJson(Map<String, dynamic> json) => _$KnownDirectoryEntryFromJson(json);

  Map<String, dynamic> toJson() => _$KnownDirectoryEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum KnownDirectoryEntryConnectorKindEnum {
@JsonValue(r'mcp')
mcp(r'mcp'),
@JsonValue(r'openapi')
openapi(r'openapi'),
@JsonValue(r'a2a')
a2a(r'a2a'),
@JsonValue(r'top20')
top20(r'top20');

const KnownDirectoryEntryConnectorKindEnum(this.value);

final String value;

@override
String toString() => value;
}


enum KnownDirectoryEntryTransportEnum {
@JsonValue(r'streamable_http')
streamableHttp(r'streamable_http'),
@JsonValue(r'sse')
sse(r'sse'),
@JsonValue(r'stdio')
stdio(r'stdio');

const KnownDirectoryEntryTransportEnum(this.value);

final String value;

@override
String toString() => value;
}


enum KnownDirectoryEntryAuthMethodEnum {
@JsonValue(r'oauth21')
KnownDirectoryEntryAuthMethodOauth21(r'oauth21'),
@JsonValue(r'api_key')
KnownDirectoryEntryAuthMethodApiKey(r'api_key'),
@JsonValue(r'oidc')
KnownDirectoryEntryAuthMethodOidc(r'oidc'),
@JsonValue(r'none')
KnownDirectoryEntryAuthMethodNone(r'none');

const KnownDirectoryEntryAuthMethodEnum(this.value);

final String value;

@override
String toString() => value;
}


enum KnownDirectoryEntryTrustTierEnum {
@JsonValue(r'verified_first_party')
verifiedFirstParty(r'verified_first_party'),
@JsonValue(r'verified_vendor')
verifiedVendor(r'verified_vendor'),
@JsonValue(r'community')
community(r'community');

const KnownDirectoryEntryTrustTierEnum(this.value);

final String value;

@override
String toString() => value;
}


