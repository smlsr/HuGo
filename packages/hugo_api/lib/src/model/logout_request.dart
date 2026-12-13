//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'logout_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class LogoutRequest {
  /// Returns a new [LogoutRequest] instance.
  LogoutRequest({

     this.refreshToken,

     this.sessionId,

     this.allSessions,
  });

      /// Optional opaque refresh token to revoke (falls back to the `hugo_refresh` HttpOnly cookie and the authenticated session `sid`).
  @JsonKey(
    
    name: r'refresh_token',
    required: false,
    includeIfNull: false,
  )


  final String? refreshToken;



      /// Optional session ULID to revoke (defaults to the caller's active session `sid`).
  @JsonKey(
    
    name: r'session_id',
    required: false,
    includeIfNull: false,
  )


  final String? sessionId;



      /// When true, revokes every active session for the authenticated user in the active account.
  @JsonKey(
    
    name: r'all_sessions',
    required: false,
    includeIfNull: false,
  )


  final bool? allSessions;





    @override
    bool operator ==(Object other) => identical(this, other) || other is LogoutRequest &&
      other.refreshToken == refreshToken &&
      other.sessionId == sessionId &&
      other.allSessions == allSessions;

    @override
    int get hashCode =>
        refreshToken.hashCode +
        sessionId.hashCode +
        allSessions.hashCode;

  factory LogoutRequest.fromJson(Map<String, dynamic> json) => _$LogoutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$LogoutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

