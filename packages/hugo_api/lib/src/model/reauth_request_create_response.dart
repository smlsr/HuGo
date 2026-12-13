//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/reauth_status.dart';
import 'package:hugo_api/src/model/token_class.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reauth_request_create_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ReauthRequestCreateResponse {
  /// Returns a new [ReauthRequestCreateResponse] instance.
  ReauthRequestCreateResponse({

    required  this.requestId,

    required  this.status,

    required  this.tokenClass,

    required  this.pollSecret,

    required  this.approveUrl,

    required  this.intervalSeconds,

    required  this.expiresAt,
  });

  @JsonKey(
    
    name: r'request_id',
    required: true,
    includeIfNull: false,
  )


  final String requestId;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final ReauthStatus status;



  @JsonKey(
    
    name: r'token_class',
    required: true,
    includeIfNull: false,
  )


  final TokenClass tokenClass;



      /// Secret handle returned once for polling `/api/v1/auth/reauth/requests/{requestId}/poll`.
  @JsonKey(
    
    name: r'poll_secret',
    required: true,
    includeIfNull: false,
  )


  final String pollSecret;



      /// Web Profile deep link where the owner can approve or deny the re-auth request.
  @JsonKey(
    
    name: r'approve_url',
    required: true,
    includeIfNull: false,
  )


  final String approveUrl;



  @JsonKey(
    
    name: r'interval_seconds',
    required: true,
    includeIfNull: false,
  )


  final int intervalSeconds;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ReauthRequestCreateResponse &&
      other.requestId == requestId &&
      other.status == status &&
      other.tokenClass == tokenClass &&
      other.pollSecret == pollSecret &&
      other.approveUrl == approveUrl &&
      other.intervalSeconds == intervalSeconds &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        requestId.hashCode +
        status.hashCode +
        tokenClass.hashCode +
        pollSecret.hashCode +
        approveUrl.hashCode +
        intervalSeconds.hashCode +
        expiresAt.hashCode;

  factory ReauthRequestCreateResponse.fromJson(Map<String, dynamic> json) => _$ReauthRequestCreateResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ReauthRequestCreateResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

