//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'upsert_team_shared_integration_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpsertTeamSharedIntegrationRequest {
  /// Returns a new [UpsertTeamSharedIntegrationRequest] instance.
  UpsertTeamSharedIntegrationRequest({

    required  this.integrationKey,

    required  this.displayName,

     this.category,

     this.description,

     this.authMode,

     this.enabled,
  });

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
    required: false,
    includeIfNull: false,
  )


  final String? category;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'auth_mode',
    required: false,
    includeIfNull: false,
  )


  final UpsertTeamSharedIntegrationRequestAuthModeEnum? authMode;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpsertTeamSharedIntegrationRequest &&
      other.integrationKey == integrationKey &&
      other.displayName == displayName &&
      other.category == category &&
      other.description == description &&
      other.authMode == authMode &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        integrationKey.hashCode +
        displayName.hashCode +
        category.hashCode +
        description.hashCode +
        authMode.hashCode +
        enabled.hashCode;

  factory UpsertTeamSharedIntegrationRequest.fromJson(Map<String, dynamic> json) => _$UpsertTeamSharedIntegrationRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpsertTeamSharedIntegrationRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum UpsertTeamSharedIntegrationRequestAuthModeEnum {
@JsonValue(r'per_member_oauth')
perMemberOauth(r'per_member_oauth'),
@JsonValue(r'org_app')
orgApp(r'org_app'),
@JsonValue(r'webhook')
webhook(r'webhook');

const UpsertTeamSharedIntegrationRequestAuthModeEnum(this.value);

final String value;

@override
String toString() => value;
}


