//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'member_team_mcp_server.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MemberTeamMcpServer {
  /// Returns a new [MemberTeamMcpServer] instance.
  MemberTeamMcpServer({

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

    required  this.memberAuthStatus,

     this.memberAccountHint,

    required  this.memberScopes,

     this.memberFingerprint,

     this.memberConnectedAt,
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


  final MemberTeamMcpServerTransportEnum transport;



  @JsonKey(
    
    name: r'auth_type',
    required: true,
    includeIfNull: false,
  )


  final MemberTeamMcpServerAuthTypeEnum authType;



  @JsonKey(
    
    name: r'required_scopes',
    required: true,
    includeIfNull: false,
  )


  final List<String> requiredScopes;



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



  @JsonKey(
    
    name: r'member_auth_status',
    required: true,
    includeIfNull: false,
  )


  final MemberTeamMcpServerMemberAuthStatusEnum memberAuthStatus;



  @JsonKey(
    
    name: r'member_account_hint',
    required: false,
    includeIfNull: false,
  )


  final String? memberAccountHint;



  @JsonKey(
    
    name: r'member_scopes',
    required: true,
    includeIfNull: false,
  )


  final List<String> memberScopes;



  @JsonKey(
    
    name: r'member_fingerprint',
    required: false,
    includeIfNull: false,
  )


  final String? memberFingerprint;



  @JsonKey(
    
    name: r'member_connected_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? memberConnectedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MemberTeamMcpServer &&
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
      other.memberAuthStatus == memberAuthStatus &&
      other.memberAccountHint == memberAccountHint &&
      other.memberScopes == memberScopes &&
      other.memberFingerprint == memberFingerprint &&
      other.memberConnectedAt == memberConnectedAt;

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
        memberAuthStatus.hashCode +
        memberAccountHint.hashCode +
        memberScopes.hashCode +
        memberFingerprint.hashCode +
        memberConnectedAt.hashCode;

  factory MemberTeamMcpServer.fromJson(Map<String, dynamic> json) => _$MemberTeamMcpServerFromJson(json);

  Map<String, dynamic> toJson() => _$MemberTeamMcpServerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum MemberTeamMcpServerTransportEnum {
@JsonValue(r'streamable_http')
streamableHttp(r'streamable_http'),
@JsonValue(r'sse')
sse(r'sse'),
@JsonValue(r'stdio')
stdio(r'stdio');

const MemberTeamMcpServerTransportEnum(this.value);

final String value;

@override
String toString() => value;
}


enum MemberTeamMcpServerAuthTypeEnum {
@JsonValue(r'oauth')
oauth(r'oauth'),
@JsonValue(r'bearer')
bearer(r'bearer'),
@JsonValue(r'header')
header(r'header');

const MemberTeamMcpServerAuthTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum MemberTeamMcpServerMemberAuthStatusEnum {
@JsonValue(r'connected')
connected(r'connected'),
@JsonValue(r'disconnected')
disconnected(r'disconnected'),
@JsonValue(r'expired')
expired(r'expired');

const MemberTeamMcpServerMemberAuthStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


