//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/team_shared_integration.dart';
import 'package:hugo_api/src/model/team_shared_plugin.dart';
import 'package:hugo_api/src/model/team_shared_skill.dart';
import 'package:hugo_api/src/model/member_team_mcp_server.dart';
import 'package:hugo_api/src/model/workspace_settings_menu_capabilities.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'workspace_capabilities.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class WorkspaceCapabilities {
  /// Returns a new [WorkspaceCapabilities] instance.
  WorkspaceCapabilities({

    required  this.accountId,

    required  this.accountName,

    required  this.accountSlug,

    required  this.accountKind,

    required  this.membershipStatus,

    required  this.isOrgAdmin,

    required  this.isPlatformAdmin,

    required  this.canAccessPrompts,

    required  this.canAccessUserStorage,

    required  this.canAccessPortalStorage,

    required  this.allowPersonalMcp,

    required  this.mcpAllowlist,

    required  this.allowPersonalIntegrations,

    required  this.allowPersonalSkills,

    required  this.allowPersonalPlugins,

    required  this.allowPersonalByok,

    required  this.cloudInferenceEnabled,

    required  this.allowedModels,

    required  this.teamMcpServers,

    required  this.teamIntegrations,

    required  this.teamSkills,

    required  this.teamPlugins,

    required  this.settingsMenu,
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


  final WorkspaceCapabilitiesAccountKindEnum accountKind;



  @JsonKey(
    
    name: r'membership_status',
    required: true,
    includeIfNull: false,
  )


  final WorkspaceCapabilitiesMembershipStatusEnum membershipStatus;



  @JsonKey(
    
    name: r'is_org_admin',
    required: true,
    includeIfNull: false,
  )


  final bool isOrgAdmin;



  @JsonKey(
    
    name: r'is_platform_admin',
    required: true,
    includeIfNull: false,
  )


  final bool isPlatformAdmin;



  @JsonKey(
    
    name: r'can_access_prompts',
    required: true,
    includeIfNull: false,
  )


  final bool canAccessPrompts;



  @JsonKey(
    
    name: r'can_access_user_storage',
    required: true,
    includeIfNull: false,
  )


  final bool canAccessUserStorage;



  @JsonKey(
    
    name: r'can_access_portal_storage',
    required: true,
    includeIfNull: false,
  )


  final bool canAccessPortalStorage;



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
    
    name: r'team_mcp_servers',
    required: true,
    includeIfNull: false,
  )


  final List<MemberTeamMcpServer> teamMcpServers;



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
    
    name: r'settings_menu',
    required: true,
    includeIfNull: false,
  )


  final WorkspaceSettingsMenuCapabilities settingsMenu;





    @override
    bool operator ==(Object other) => identical(this, other) || other is WorkspaceCapabilities &&
      other.accountId == accountId &&
      other.accountName == accountName &&
      other.accountSlug == accountSlug &&
      other.accountKind == accountKind &&
      other.membershipStatus == membershipStatus &&
      other.isOrgAdmin == isOrgAdmin &&
      other.isPlatformAdmin == isPlatformAdmin &&
      other.canAccessPrompts == canAccessPrompts &&
      other.canAccessUserStorage == canAccessUserStorage &&
      other.canAccessPortalStorage == canAccessPortalStorage &&
      other.allowPersonalMcp == allowPersonalMcp &&
      other.mcpAllowlist == mcpAllowlist &&
      other.allowPersonalIntegrations == allowPersonalIntegrations &&
      other.allowPersonalSkills == allowPersonalSkills &&
      other.allowPersonalPlugins == allowPersonalPlugins &&
      other.allowPersonalByok == allowPersonalByok &&
      other.cloudInferenceEnabled == cloudInferenceEnabled &&
      other.allowedModels == allowedModels &&
      other.teamMcpServers == teamMcpServers &&
      other.teamIntegrations == teamIntegrations &&
      other.teamSkills == teamSkills &&
      other.teamPlugins == teamPlugins &&
      other.settingsMenu == settingsMenu;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountName.hashCode +
        accountSlug.hashCode +
        accountKind.hashCode +
        membershipStatus.hashCode +
        isOrgAdmin.hashCode +
        isPlatformAdmin.hashCode +
        canAccessPrompts.hashCode +
        canAccessUserStorage.hashCode +
        canAccessPortalStorage.hashCode +
        allowPersonalMcp.hashCode +
        mcpAllowlist.hashCode +
        allowPersonalIntegrations.hashCode +
        allowPersonalSkills.hashCode +
        allowPersonalPlugins.hashCode +
        allowPersonalByok.hashCode +
        cloudInferenceEnabled.hashCode +
        allowedModels.hashCode +
        teamMcpServers.hashCode +
        teamIntegrations.hashCode +
        teamSkills.hashCode +
        teamPlugins.hashCode +
        settingsMenu.hashCode;

  factory WorkspaceCapabilities.fromJson(Map<String, dynamic> json) => _$WorkspaceCapabilitiesFromJson(json);

  Map<String, dynamic> toJson() => _$WorkspaceCapabilitiesToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum WorkspaceCapabilitiesAccountKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const WorkspaceCapabilitiesAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


enum WorkspaceCapabilitiesMembershipStatusEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const WorkspaceCapabilitiesMembershipStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


