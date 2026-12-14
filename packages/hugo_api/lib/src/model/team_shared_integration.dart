//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_shared_integration.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamSharedIntegration {
  /// Returns a new [TeamSharedIntegration] instance.
  TeamSharedIntegration({

    required  this.id,

    required  this.accountId,

    required  this.integrationKey,

    required  this.displayName,

    required  this.category,

    required  this.description,

    required  this.authMode,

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
    
    name: r'integration_key',
    required: true,
    includeIfNull: false,
  )


  final String integrationKey;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'category',
    required: true,
    includeIfNull: false,
  )


  final String category;



  @JsonKey(
    
    name: r'description',
    required: true,
    includeIfNull: false,
  )


  final String description;



  @JsonKey(
    
    name: r'auth_mode',
    required: true,
    includeIfNull: false,
  )


  final TeamSharedIntegrationAuthModeEnum authMode;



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
    bool operator ==(Object other) => identical(this, other) || other is TeamSharedIntegration &&
      other.id == id &&
      other.accountId == accountId &&
      other.integrationKey == integrationKey &&
      other.displayName == displayName &&
      other.category == category &&
      other.description == description &&
      other.authMode == authMode &&
      other.enabled == enabled &&
      other.updatedBy == updatedBy &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        integrationKey.hashCode +
        displayName.hashCode +
        category.hashCode +
        description.hashCode +
        authMode.hashCode +
        enabled.hashCode +
        updatedBy.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory TeamSharedIntegration.fromJson(Map<String, dynamic> json) => _$TeamSharedIntegrationFromJson(json);

  Map<String, dynamic> toJson() => _$TeamSharedIntegrationToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamSharedIntegrationAuthModeEnum {
@JsonValue(r'per_member_oauth')
perMemberOauth(r'per_member_oauth'),
@JsonValue(r'org_app')
orgApp(r'org_app'),
@JsonValue(r'webhook')
webhook(r'webhook');

const TeamSharedIntegrationAuthModeEnum(this.value);

final String value;

@override
String toString() => value;
}


