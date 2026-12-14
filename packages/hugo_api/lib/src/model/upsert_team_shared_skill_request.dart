//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'upsert_team_shared_skill_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpsertTeamSharedSkillRequest {
  /// Returns a new [UpsertTeamSharedSkillRequest] instance.
  UpsertTeamSharedSkillRequest({

    required  this.skillKey,

    required  this.displayName,

     this.description,

     this.enabled,
  });

  @JsonKey(
    
    name: r'skill_key',
    required: true,
    includeIfNull: false,
  )


  final String skillKey;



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
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpsertTeamSharedSkillRequest &&
      other.skillKey == skillKey &&
      other.displayName == displayName &&
      other.description == description &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        skillKey.hashCode +
        displayName.hashCode +
        description.hashCode +
        enabled.hashCode;

  factory UpsertTeamSharedSkillRequest.fromJson(Map<String, dynamic> json) => _$UpsertTeamSharedSkillRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpsertTeamSharedSkillRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

