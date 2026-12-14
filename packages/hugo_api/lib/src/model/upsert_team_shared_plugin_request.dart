//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'upsert_team_shared_plugin_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpsertTeamSharedPluginRequest {
  /// Returns a new [UpsertTeamSharedPluginRequest] instance.
  UpsertTeamSharedPluginRequest({

    required  this.pluginName,

    required  this.displayName,

     this.description,

     this.pinnedVersion,

     this.enabled,
  });

  @JsonKey(
    
    name: r'plugin_name',
    required: true,
    includeIfNull: false,
  )


  final String pluginName;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'pinned_version',
    required: false,
    includeIfNull: false,
  )


  final String? pinnedVersion;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpsertTeamSharedPluginRequest &&
      other.pluginName == pluginName &&
      other.displayName == displayName &&
      other.description == description &&
      other.pinnedVersion == pinnedVersion &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        pluginName.hashCode +
        displayName.hashCode +
        description.hashCode +
        pinnedVersion.hashCode +
        enabled.hashCode;

  factory UpsertTeamSharedPluginRequest.fromJson(Map<String, dynamic> json) => _$UpsertTeamSharedPluginRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpsertTeamSharedPluginRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

