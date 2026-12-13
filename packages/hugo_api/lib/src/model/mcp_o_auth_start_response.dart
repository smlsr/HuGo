//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_o_auth_start_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpOAuthStartResponse {
  /// Returns a new [McpOAuthStartResponse] instance.
  McpOAuthStartResponse({

    required  this.serverId,

    required  this.authorizationUrl,

    required  this.state,

    required  this.redirectUri,

    required  this.callbackMode,

     this.clientId,

     this.dynamicClient,

     this.scopes,

    required  this.expiresAt,
  });

  @JsonKey(
    
    name: r'server_id',
    required: true,
    includeIfNull: false,
  )


  final String serverId;



  @JsonKey(
    
    name: r'authorization_url',
    required: true,
    includeIfNull: false,
  )


  final String authorizationUrl;



  @JsonKey(
    
    name: r'state',
    required: true,
    includeIfNull: false,
  )


  final String state;



  @JsonKey(
    
    name: r'redirect_uri',
    required: true,
    includeIfNull: false,
  )


  final String redirectUri;



  @JsonKey(
    
    name: r'callback_mode',
    required: true,
    includeIfNull: false,
  )


  final McpOAuthStartResponseCallbackModeEnum callbackMode;



  @JsonKey(
    
    name: r'client_id',
    required: false,
    includeIfNull: false,
  )


  final String? clientId;



  @JsonKey(
    
    name: r'dynamic_client',
    required: false,
    includeIfNull: false,
  )


  final bool? dynamicClient;



  @JsonKey(
    
    name: r'scopes',
    required: false,
    includeIfNull: false,
  )


  final List<String>? scopes;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpOAuthStartResponse &&
      other.serverId == serverId &&
      other.authorizationUrl == authorizationUrl &&
      other.state == state &&
      other.redirectUri == redirectUri &&
      other.callbackMode == callbackMode &&
      other.clientId == clientId &&
      other.dynamicClient == dynamicClient &&
      other.scopes == scopes &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        serverId.hashCode +
        authorizationUrl.hashCode +
        state.hashCode +
        redirectUri.hashCode +
        callbackMode.hashCode +
        clientId.hashCode +
        dynamicClient.hashCode +
        scopes.hashCode +
        expiresAt.hashCode;

  factory McpOAuthStartResponse.fromJson(Map<String, dynamic> json) => _$McpOAuthStartResponseFromJson(json);

  Map<String, dynamic> toJson() => _$McpOAuthStartResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum McpOAuthStartResponseCallbackModeEnum {
@JsonValue(r'cloud')
cloud(r'cloud'),
@JsonValue(r'local_loopback')
localLoopback(r'local_loopback');

const McpOAuthStartResponseCallbackModeEnum(this.value);

final String value;

@override
String toString() => value;
}


