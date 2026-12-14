//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'update_team_mcp_server_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpdateTeamMcpServerRequest {
  /// Returns a new [UpdateTeamMcpServerRequest] instance.
  UpdateTeamMcpServerRequest({

     this.displayName,

     this.description,

     this.serverUrl,

     this.transport,

     this.authType,

     this.requiredScopes,

     this.enabled,
  });

  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'server_url',
    required: false,
    includeIfNull: false,
  )


  final String? serverUrl;



  @JsonKey(
    
    name: r'transport',
    required: false,
    includeIfNull: false,
  )


  final UpdateTeamMcpServerRequestTransportEnum? transport;



  @JsonKey(
    
    name: r'auth_type',
    required: false,
    includeIfNull: false,
  )


  final UpdateTeamMcpServerRequestAuthTypeEnum? authType;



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
    bool operator ==(Object other) => identical(this, other) || other is UpdateTeamMcpServerRequest &&
      other.displayName == displayName &&
      other.description == description &&
      other.serverUrl == serverUrl &&
      other.transport == transport &&
      other.authType == authType &&
      other.requiredScopes == requiredScopes &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        displayName.hashCode +
        description.hashCode +
        serverUrl.hashCode +
        transport.hashCode +
        authType.hashCode +
        requiredScopes.hashCode +
        enabled.hashCode;

  factory UpdateTeamMcpServerRequest.fromJson(Map<String, dynamic> json) => _$UpdateTeamMcpServerRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpdateTeamMcpServerRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum UpdateTeamMcpServerRequestTransportEnum {
@JsonValue(r'streamable_http')
streamableHttp(r'streamable_http'),
@JsonValue(r'sse')
sse(r'sse'),
@JsonValue(r'stdio')
stdio(r'stdio');

const UpdateTeamMcpServerRequestTransportEnum(this.value);

final String value;

@override
String toString() => value;
}


enum UpdateTeamMcpServerRequestAuthTypeEnum {
@JsonValue(r'oauth')
oauth(r'oauth'),
@JsonValue(r'bearer')
bearer(r'bearer'),
@JsonValue(r'header')
header(r'header');

const UpdateTeamMcpServerRequestAuthTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


