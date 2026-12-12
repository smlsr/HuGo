//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'integration_template.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class IntegrationTemplate {
  /// Returns a new [IntegrationTemplate] instance.
  IntegrationTemplate({

    required  this.id,

    required  this.vendorName,

    required  this.category,

    required  this.connectorKind,

    required  this.domains,

     this.defaultTransport,

     this.defaultUrl,

     this.defaultCommand,

     this.defaultArgs,

     this.defaultRunsOn,

    required  this.authMethod,

     this.requiredEnvKeys,

     this.requiredHeaderKeys,

     this.oauthScopes,

    required  this.trustTier,

     this.docsUrl,

     this.summary,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'vendor_name',
    required: true,
    includeIfNull: false,
  )


  final String vendorName;



  @JsonKey(
    
    name: r'category',
    required: true,
    includeIfNull: false,
  )


  final String category;



  @JsonKey(
    
    name: r'connector_kind',
    required: true,
    includeIfNull: false,
  )


  final String connectorKind;



  @JsonKey(
    
    name: r'domains',
    required: true,
    includeIfNull: false,
  )


  final List<String> domains;



  @JsonKey(
    
    name: r'default_transport',
    required: false,
    includeIfNull: false,
  )


  final String? defaultTransport;



  @JsonKey(
    
    name: r'default_url',
    required: false,
    includeIfNull: false,
  )


  final String? defaultUrl;



  @JsonKey(
    
    name: r'default_command',
    required: false,
    includeIfNull: false,
  )


  final String? defaultCommand;



  @JsonKey(
    
    name: r'default_args',
    required: false,
    includeIfNull: false,
  )


  final List<String>? defaultArgs;



  @JsonKey(
    
    name: r'default_runs_on',
    required: false,
    includeIfNull: false,
  )


  final String? defaultRunsOn;



  @JsonKey(
    
    name: r'auth_method',
    required: true,
    includeIfNull: false,
  )


  final String authMethod;



  @JsonKey(
    
    name: r'required_env_keys',
    required: false,
    includeIfNull: false,
  )


  final List<String>? requiredEnvKeys;



  @JsonKey(
    
    name: r'required_header_keys',
    required: false,
    includeIfNull: false,
  )


  final List<String>? requiredHeaderKeys;



  @JsonKey(
    
    name: r'oauth_scopes',
    required: false,
    includeIfNull: false,
  )


  final List<String>? oauthScopes;



  @JsonKey(
    
    name: r'trust_tier',
    required: true,
    includeIfNull: false,
  )


  final String trustTier;



  @JsonKey(
    
    name: r'docs_url',
    required: false,
    includeIfNull: false,
  )


  final String? docsUrl;



  @JsonKey(
    
    name: r'summary',
    required: false,
    includeIfNull: false,
  )


  final String? summary;





    @override
    bool operator ==(Object other) => identical(this, other) || other is IntegrationTemplate &&
      other.id == id &&
      other.vendorName == vendorName &&
      other.category == category &&
      other.connectorKind == connectorKind &&
      other.domains == domains &&
      other.defaultTransport == defaultTransport &&
      other.defaultUrl == defaultUrl &&
      other.defaultCommand == defaultCommand &&
      other.defaultArgs == defaultArgs &&
      other.defaultRunsOn == defaultRunsOn &&
      other.authMethod == authMethod &&
      other.requiredEnvKeys == requiredEnvKeys &&
      other.requiredHeaderKeys == requiredHeaderKeys &&
      other.oauthScopes == oauthScopes &&
      other.trustTier == trustTier &&
      other.docsUrl == docsUrl &&
      other.summary == summary;

    @override
    int get hashCode =>
        id.hashCode +
        vendorName.hashCode +
        category.hashCode +
        connectorKind.hashCode +
        domains.hashCode +
        defaultTransport.hashCode +
        defaultUrl.hashCode +
        defaultCommand.hashCode +
        defaultArgs.hashCode +
        defaultRunsOn.hashCode +
        authMethod.hashCode +
        requiredEnvKeys.hashCode +
        requiredHeaderKeys.hashCode +
        oauthScopes.hashCode +
        trustTier.hashCode +
        docsUrl.hashCode +
        summary.hashCode;

  factory IntegrationTemplate.fromJson(Map<String, dynamic> json) => _$IntegrationTemplateFromJson(json);

  Map<String, dynamic> toJson() => _$IntegrationTemplateToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

