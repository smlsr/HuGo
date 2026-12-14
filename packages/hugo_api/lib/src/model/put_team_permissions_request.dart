//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_team_permissions_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutTeamPermissionsRequest {
  /// Returns a new [PutTeamPermissionsRequest] instance.
  PutTeamPermissionsRequest({

     this.allowPersonalMcp,

     this.mcpAllowlist,

     this.allowPersonalIntegrations,

     this.allowPersonalSkills,

     this.allowPersonalPlugins,

     this.allowPersonalByok,

     this.cloudInferenceEnabled,

     this.allowedModels,
  });

  @JsonKey(
    
    name: r'allow_personal_mcp',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalMcp;



  @JsonKey(
    
    name: r'mcp_allowlist',
    required: false,
    includeIfNull: false,
  )


  final List<String>? mcpAllowlist;



  @JsonKey(
    
    name: r'allow_personal_integrations',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalIntegrations;



  @JsonKey(
    
    name: r'allow_personal_skills',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalSkills;



  @JsonKey(
    
    name: r'allow_personal_plugins',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalPlugins;



  @JsonKey(
    
    name: r'allow_personal_byok',
    required: false,
    includeIfNull: false,
  )


  final bool? allowPersonalByok;



  @JsonKey(
    
    name: r'cloud_inference_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? cloudInferenceEnabled;



  @JsonKey(
    
    name: r'allowed_models',
    required: false,
    includeIfNull: false,
  )


  final List<String>? allowedModels;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutTeamPermissionsRequest &&
      other.allowPersonalMcp == allowPersonalMcp &&
      other.mcpAllowlist == mcpAllowlist &&
      other.allowPersonalIntegrations == allowPersonalIntegrations &&
      other.allowPersonalSkills == allowPersonalSkills &&
      other.allowPersonalPlugins == allowPersonalPlugins &&
      other.allowPersonalByok == allowPersonalByok &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.allowedModels == allowedModels;

    @override
    int get hashCode =>
        allowPersonalMcp.hashCode +
        mcpAllowlist.hashCode +
        allowPersonalIntegrations.hashCode +
        allowPersonalSkills.hashCode +
        allowPersonalPlugins.hashCode +
        allowPersonalByok.hashCode +
        cloudInferenceEnabled.hashCode +
        allowedModels.hashCode;

  factory PutTeamPermissionsRequest.fromJson(Map<String, dynamic> json) => _$PutTeamPermissionsRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutTeamPermissionsRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

