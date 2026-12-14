//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/settings_menu_item_capability.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'workspace_settings_menu_capabilities.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class WorkspaceSettingsMenuCapabilities {
  /// Returns a new [WorkspaceSettingsMenuCapabilities] instance.
  WorkspaceSettingsMenuCapabilities({

    required  this.skills,

    required  this.plugins,

    required  this.mcp,

    required  this.integrations,

    required  this.models,

    required  this.byok,

    required  this.prompts,

    required  this.storage,
  });

  @JsonKey(
    
    name: r'skills',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability skills;



  @JsonKey(
    
    name: r'plugins',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability plugins;



  @JsonKey(
    
    name: r'mcp',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability mcp;



  @JsonKey(
    
    name: r'integrations',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability integrations;



  @JsonKey(
    
    name: r'models',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability models;



  @JsonKey(
    
    name: r'byok',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability byok;



  @JsonKey(
    
    name: r'prompts',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability prompts;



  @JsonKey(
    
    name: r'storage',
    required: true,
    includeIfNull: false,
  )


  final SettingsMenuItemCapability storage;





    @override
    bool operator ==(Object other) => identical(this, other) || other is WorkspaceSettingsMenuCapabilities &&
      other.skills == skills &&
      other.plugins == plugins &&
      other.mcp == mcp &&
      other.integrations == integrations &&
      other.models == models &&
      other.byok == byok &&
      other.prompts == prompts &&
      other.storage == storage;

    @override
    int get hashCode =>
        skills.hashCode +
        plugins.hashCode +
        mcp.hashCode +
        integrations.hashCode +
        models.hashCode +
        byok.hashCode +
        prompts.hashCode +
        storage.hashCode;

  factory WorkspaceSettingsMenuCapabilities.fromJson(Map<String, dynamic> json) => _$WorkspaceSettingsMenuCapabilitiesFromJson(json);

  Map<String, dynamic> toJson() => _$WorkspaceSettingsMenuCapabilitiesToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

