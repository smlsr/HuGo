//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/app_auth_callback_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'app_auth_handoff_start_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AppAuthHandoffStartResponse {
  /// Returns a new [AppAuthHandoffStartResponse] instance.
  AppAuthHandoffStartResponse({

    required  this.handoffId,

    required  this.authorizeUrl,

    required  this.callbackMode,

    required  this.expiresIn,

    required  this.expiresAt,
  });

      /// Canonical handoff ULID.
  @JsonKey(
    
    name: r'handoff_id',
    required: true,
    includeIfNull: false,
  )


  final String handoffId;



      /// Cloud web login URL the client opens in the system browser (client appends `#handoff_key=<key>` locally as a URL fragment that is never sent to the server).
  @JsonKey(
    
    name: r'authorize_url',
    required: true,
    includeIfNull: false,
  )


  final String authorizeUrl;



  @JsonKey(
    
    name: r'callback_mode',
    required: true,
    includeIfNull: false,
  )


  final AppAuthCallbackMode callbackMode;



      /// Handoff lifetime in seconds (`600`).
  @JsonKey(
    
    name: r'expires_in',
    required: true,
    includeIfNull: false,
  )


  final int expiresIn;



      /// UTC RFC 3339 expiration timestamp of the pending handoff.
  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AppAuthHandoffStartResponse &&
      other.handoffId == handoffId &&
      other.authorizeUrl == authorizeUrl &&
      other.callbackMode == callbackMode &&
      other.expiresIn == expiresIn &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        handoffId.hashCode +
        authorizeUrl.hashCode +
        callbackMode.hashCode +
        expiresIn.hashCode +
        expiresAt.hashCode;

  factory AppAuthHandoffStartResponse.fromJson(Map<String, dynamic> json) => _$AppAuthHandoffStartResponseFromJson(json);

  Map<String, dynamic> toJson() => _$AppAuthHandoffStartResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

