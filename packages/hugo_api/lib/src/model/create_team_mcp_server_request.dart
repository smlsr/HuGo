//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_team_mcp_server_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateTeamMcpServerRequest {
  /// Returns a new [CreateTeamMcpServerRequest] instance.
  CreateTeamMcpServerRequest({

    required  this.name,

    required  this.displayName,

     this.description,

    required  this.serverUrl,

    required  this.transport,

    required  this.authType,

     this.requiredScopes,

     this.enabled,
  });

  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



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
    
    name: r'server_url',
    required: true,
    includeIfNull: false,
  )


  final String serverUrl;



  @JsonKey(
    
    name: r'transport',
    required: true,
    includeIfNull: false,
  )


  final CreateTeamMcpServerRequestTransportEnum transport;



  @JsonKey(
    
    name: r'auth_type',
    required: true,
    includeIfNull: false,
  )


  final CreateTeamMcpServerRequestAuthTypeEnum authType;



  @JsonKey(
    
    name: r'required_scopes',
    required: false,
    includeIfNull: false,
  )


  final List<String>? requiredScopes;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateTeamMcpServerRequest &&
      other.name == name &&
      other.displayName == displayName &&
      other.description == description &&
      other.serverUrl == serverUrl &&
      other.transport == transport &&
      other.authType == authType &&
      other.requiredScopes == requiredScopes &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        name.hashCode +
        displayName.hashCode +
        description.hashCode +
        serverUrl.hashCode +
        transport.hashCode +
        authType.hashCode +
        requiredScopes.hashCode +
        enabled.hashCode;

  factory CreateTeamMcpServerRequest.fromJson(Map<String, dynamic> json) => _$CreateTeamMcpServerRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateTeamMcpServerRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum CreateTeamMcpServerRequestTransportEnum {
@JsonValue(r'streamable_http')
streamableHttp(r'streamable_http'),
@JsonValue(r'sse')
sse(r'sse'),
@JsonValue(r'stdio')
stdio(r'stdio');

const CreateTeamMcpServerRequestTransportEnum(this.value);

final String value;

@override
String toString() => value;
}


enum CreateTeamMcpServerRequestAuthTypeEnum {
@JsonValue(r'oauth')
oauth(r'oauth'),
@JsonValue(r'bearer')
bearer(r'bearer'),
@JsonValue(r'header')
header(r'header');

const CreateTeamMcpServerRequestAuthTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


