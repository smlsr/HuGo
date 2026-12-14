//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'connect_team_mcp_auth_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ConnectTeamMcpAuthRequest {
  /// Returns a new [ConnectTeamMcpAuthRequest] instance.
  ConnectTeamMcpAuthRequest({

    required  this.credential,

     this.accountHint,

     this.scopes,
  });

      /// Caller's own personal OAuth token, bearer token, or header credential; sealed with envelope encryption and never echoed back.
  @JsonKey(
    
    name: r'credential',
    required: true,
    includeIfNull: false,
  )


  final String credential;



      /// Optional human-readable hint (e.g. caller's own email or handle on the upstream service).
  @JsonKey(
    
    name: r'account_hint',
    required: false,
    includeIfNull: false,
  )


  final String? accountHint;



  @JsonKey(
    
    name: r'scopes',
    required: false,
    includeIfNull: false,
  )


  final List<String>? scopes;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ConnectTeamMcpAuthRequest &&
      other.credential == credential &&
      other.accountHint == accountHint &&
      other.scopes == scopes;

    @override
    int get hashCode =>
        credential.hashCode +
        accountHint.hashCode +
        scopes.hashCode;

  factory ConnectTeamMcpAuthRequest.fromJson(Map<String, dynamic> json) => _$ConnectTeamMcpAuthRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ConnectTeamMcpAuthRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

