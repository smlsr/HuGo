//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_mcp_server.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamMcpServer {
  /// Returns a new [TeamMcpServer] instance.
  TeamMcpServer({

    required  this.id,

    required  this.accountId,

    required  this.name,

    required  this.displayName,

    required  this.description,

    required  this.serverUrl,

    required  this.transport,

    required  this.authType,

    required  this.requiredScopes,

    required  this.perMemberAuth,

    required  this.enabled,

    required  this.connectedMemberCount,

    required  this.version,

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
    required: true,
    includeIfNull: false,
  )


  final String description;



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


  final TeamMcpServerTransportEnum transport;



  @JsonKey(
    
    name: r'auth_type',
    required: true,
    includeIfNull: false,
  )


  final TeamMcpServerAuthTypeEnum authType;



  @JsonKey(
    
    name: r'required_scopes',
    required: true,
    includeIfNull: false,
  )


  final List<String> requiredScopes;



      /// Always true; every Org member authenticates with their own per-user credentials.
  @JsonKey(
    
    name: r'per_member_auth',
    required: true,
    includeIfNull: false,
  )


  final bool perMemberAuth;



  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



          // minimum: 0
  @JsonKey(
    
    name: r'connected_member_count',
    required: true,
    includeIfNull: false,
  )


  final int connectedMemberCount;



          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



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
    bool operator ==(Object other) => identical(this, other) || other is TeamMcpServer &&
      other.id == id &&
      other.accountId == accountId &&
      other.name == name &&
      other.displayName == displayName &&
      other.description == description &&
      other.serverUrl == serverUrl &&
      other.transport == transport &&
      other.authType == authType &&
      other.requiredScopes == requiredScopes &&
      other.perMemberAuth == perMemberAuth &&
      other.enabled == enabled &&
      other.connectedMemberCount == connectedMemberCount &&
      other.version == version &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        name.hashCode +
        displayName.hashCode +
        description.hashCode +
        serverUrl.hashCode +
        transport.hashCode +
        authType.hashCode +
        requiredScopes.hashCode +
        perMemberAuth.hashCode +
        enabled.hashCode +
        connectedMemberCount.hashCode +
        version.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory TeamMcpServer.fromJson(Map<String, dynamic> json) => _$TeamMcpServerFromJson(json);

  Map<String, dynamic> toJson() => _$TeamMcpServerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum TeamMcpServerTransportEnum {
@JsonValue(r'streamable_http')
streamableHttp(r'streamable_http'),
@JsonValue(r'sse')
sse(r'sse'),
@JsonValue(r'stdio')
stdio(r'stdio');

const TeamMcpServerTransportEnum(this.value);

final String value;

@override
String toString() => value;
}


enum TeamMcpServerAuthTypeEnum {
@JsonValue(r'oauth')
oauth(r'oauth'),
@JsonValue(r'bearer')
bearer(r'bearer'),
@JsonValue(r'header')
header(r'header');

const TeamMcpServerAuthTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


