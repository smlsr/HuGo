//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_shared_skill.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamSharedSkill {
  /// Returns a new [TeamSharedSkill] instance.
  TeamSharedSkill({

    required  this.id,

    required  this.accountId,

    required  this.skillKey,

    required  this.displayName,

    required  this.description,

    required  this.enabled,

    required  this.updatedBy,

    required  this.createdAt,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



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
    required: true,
    includeIfNull: false,
  )


  final String description;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



  @JsonKey(
    
    name: r'updated_by',
    required: true,
    includeIfNull: false,
  )


  final String updatedBy;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamSharedSkill &&
      other.id == id &&
      other.accountId == accountId &&
      other.skillKey == skillKey &&
      other.displayName == displayName &&
      other.description == description &&
      other.enabled == enabled &&
      other.updatedBy == updatedBy &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        skillKey.hashCode +
        displayName.hashCode +
        description.hashCode +
        enabled.hashCode +
        updatedBy.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory TeamSharedSkill.fromJson(Map<String, dynamic> json) => _$TeamSharedSkillFromJson(json);

  Map<String, dynamic> toJson() => _$TeamSharedSkillToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

