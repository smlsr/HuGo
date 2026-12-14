//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/team_shared_integration.dart';
import 'package:hugo_api/src/model/team_shared_plugin.dart';
import 'package:hugo_api/src/model/team_storage_policy_summary.dart';
import 'package:hugo_api/src/model/team_prompts_policy_summary.dart';
import 'package:hugo_api/src/model/team_mcp_server.dart';
import 'package:hugo_api/src/model/team_shared_skill.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_permissions_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamPermissionsConfig {
  /// Returns a new [TeamPermissionsConfig] instance.
  TeamPermissionsConfig({

    required  this.accountId,

    required  this.accountName,

    required  this.accountSlug,

    required  this.accountKind,

    required  this.allowPersonalMcp,

    required  this.mcpAllowlist,

    required  this.allowPersonalIntegrations,

    required  this.allowPersonalSkills,

    required  this.allowPersonalPlugins,

    required  this.allowPersonalByok,

    required  this.cloudInferenceEnabled,

    required  this.allowedModels,

    required  this.availableModels,

    required  this.teamMcpServers,

    required  this.teamIntegrations,

    required  this.teamSkills,

    required  this.teamPlugins,

    required  this.promptsPolicy,

    required  this.storagePolicy,

    required  this.version,

    required  this.updatedBy,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



  @JsonKey(
    
    name: r'account_name',
    required: true,
    includeIfNull: false,
  )


  final String accountName;



  @JsonKey(
    
    name: r'account_slug',
    required: true,
    includeIfNull: false,
  )


  final String accountSlug;



  @JsonKey(
    
    name: r'account_kind',
    required: true,
    includeIfNull: false,
  )


  final TeamPermissionsConfigAccountKindEnum accountKind;



  @JsonKey(
    
    name: r'allow_personal_mcp',
    required: true,
    includeIfNull: false,
  )


  final bool allowPersonalMcp;



  @JsonKey(
    
    name: r'mcp_allowlist',
    required: true,
    includeIfNull: false,
  )


  final List<String> mcpAllowlist;



  @JsonKey(
    
    name: r'allow_personal_integrations',
    required: true,
    includeIfNull: false,
  )


  final bool allowPersonalIntegrations;



  @JsonKey(
    
    name: r'allow_personal_skills',
    required: true,
    includeIfNull: false,
  )


  final bool allowPersonalSkills;



  @JsonKey(
    
    name: r'allow_personal_plugins',
    required: true,
    includeIfNull: false,
  )


  final bool allowPersonalPlugins;



  @JsonKey(
    
    name: r'allow_personal_byok',
    required: true,
    includeIfNull: false,
  )


  final bool allowPersonalByok;



  @JsonKey(
    
    name: r'cloud_inference_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool cloudInferenceEnabled;



  @JsonKey(
    
    name: r'allowed_models',
    required: true,
    includeIfNull: false,
  )


  final List<String> allowedModels;



  @JsonKey(
    
    name: r'available_models',
    required: true,
    includeIfNull: false,
  )


  final List<String> availableModels;



  @JsonKey(
    
    name: r'team_mcp_servers',
    required: true,
    includeIfNull: false,
  )


  final List<TeamMcpServer> teamMcpServers;



  @JsonKey(
    
    name: r'team_integrations',
    required: true,
    includeIfNull: false,
  )


  final List<TeamSharedIntegration> teamIntegrations;



  @JsonKey(
    
    name: r'team_skills',
    required: true,
    includeIfNull: false,
  )


  final List<TeamSharedSkill> teamSkills;



  @JsonKey(
    
    name: r'team_plugins',
    required: true,
    includeIfNull: false,
  )


  final List<TeamSharedPlugin> teamPlugins;



  @JsonKey(
    
    name: r'prompts_policy',
    required: true,
    includeIfNull: false,
  )


  final TeamPromptsPolicySummary promptsPolicy;



  @JsonKey(
    
    name: r'storage_policy',
    required: true,
    includeIfNull: false,
  )


  final TeamStoragePolicySummary storagePolicy;



          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'updated_by',
    required: true,
    includeIfNull: false,
  )


  final String updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamPermissionsConfig &&
      other.accountId == accountId &&
      other.accountName == accountName &&
      other.accountSlug == accountSlug &&
      other.accountKind == accountKind &&
      other.allowPersonalMcp == allowPersonalMcp &&
      other.mcpAllowlist == mcpAllowlist &&
      other.allowPersonalIntegrations == allowPersonalIntegrations &&
      other.allowPersonalSkills == allowPersonalSkills &&
      other.allowPersonalPlugins == allowPersonalPlugins &&
      other.allowPersonalByok == allowPersonalByok &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.allowedModels == allowedModels &&
      other.availableModels == availableModels &&
      other.teamMcpServers == teamMcpServers &&
      other.teamIntegrations == teamIntegrations &&
      other.teamSkills == teamSkills &&
      other.teamPlugins == teamPlugins &&
      other.promptsPolicy == promptsPolicy &&
      other.storagePolicy == storagePolicy &&
      other.version == version &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountName.hashCode +
        accountSlug.hashCode +
        accountKind.hashCode +
        allowPersonalMcp.hashCode +
        mcpAllowlist.hashCode +
        allowPersonalIntegrations.hashCode +
        allowPersonalSkills.hashCode +
        allowPersonalPlugins.hashCode +
        allowPersonalByok.hashCode +
        cloudInferenceEnabled.hashCode +
        allowedModels.hashCode +
        availableModels.hashCode +
        teamMcpServers.hashCode +
        teamIntegrations.hashCode +
        teamSkills.hashCode +
        teamPlugins.hashCode +
        promptsPolicy.hashCode +
        storagePolicy.hashCode +
        version.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode;

  factory TeamPermissionsConfig.fromJson(Map<String, dynamic> json) => _$TeamPermissionsConfigFromJson(json);

  Map<String, dynamic> toJson() => _$TeamPermissionsConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamPermissionsConfigAccountKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const TeamPermissionsConfigAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


