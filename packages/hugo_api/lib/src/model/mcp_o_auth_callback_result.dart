//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mcp_o_auth_callback_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class McpOAuthCallbackResult {
  /// Returns a new [McpOAuthCallbackResult] instance.
  McpOAuthCallbackResult({

    required  this.status,

    required  this.serverId,

     this.clientId,

     this.scopes,

     this.expiresAt,

     this.hasRefresh,
  });

  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;



  @JsonKey(
    
    name: r'server_id',
    required: true,
    includeIfNull: false,
  )


  final String serverId;



  @JsonKey(
    
    name: r'client_id',
    required: false,
    includeIfNull: false,
  )


  final String? clientId;



  @JsonKey(
    
    name: r'scopes',
    required: false,
    includeIfNull: false,
  )


  final List<String>? scopes;



  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;



  @JsonKey(
    
    name: r'has_refresh',
    required: false,
    includeIfNull: false,
  )


  final bool? hasRefresh;





    @override
    bool operator ==(Object other) => identical(this, other) || other is McpOAuthCallbackResult &&
      other.status == status &&
      other.serverId == serverId &&
      other.clientId == clientId &&
      other.scopes == scopes &&
      other.expiresAt == expiresAt &&
      other.hasRefresh == hasRefresh;

    @override
    int get hashCode =>
        status.hashCode +
        serverId.hashCode +
        clientId.hashCode +
        scopes.hashCode +
        expiresAt.hashCode +
        hasRefresh.hashCode;

  factory McpOAuthCallbackResult.fromJson(Map<String, dynamic> json) => _$McpOAuthCallbackResultFromJson(json);

  Map<String, dynamic> toJson() => _$McpOAuthCallbackResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

