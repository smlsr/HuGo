//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/token_class.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'session.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Session {
  /// Returns a new [Session] instance.
  Session({

     this.sessionId,

     this.accessToken,

     this.refreshToken,

     this.tokenType,

     this.expiresIn,

     this.expiresAt,

     this.accountId,

     this.accountSlug,

     this.userId,

     this.email,

     this.displayName,

     this.tokenClass,

     this.maxExpiresAt,

     this.idleExpiresAt,

     this.reauthRequired,

     this.reauthReason,

     this.provisioned,

     this.deviceId,
  });

      /// Canonical session ULID (`sid` claim in the access JWT).
  @JsonKey(
    
    name: r'session_id',
    required: false,
    includeIfNull: false,
  )


  final String? sessionId;



      /// Signed 15-minute EdDSA access JWT (`Bearer` credential).
  @JsonKey(
    
    name: r'access_token',
    required: false,
    includeIfNull: false,
  )


  final String? accessToken;



      /// Rotating opaque refresh token stored SHA-256 hashed in `sessions`.
  @JsonKey(
    
    name: r'refresh_token',
    required: false,
    includeIfNull: false,
  )


  final String? refreshToken;



      /// HTTP Authorization scheme (`Bearer`).
  @JsonKey(
    
    name: r'token_type',
    required: false,
    includeIfNull: false,
  )


  final String? tokenType;



      /// Access token lifetime in seconds (`900`).
  @JsonKey(
    
    name: r'expires_in',
    required: false,
    includeIfNull: false,
  )


  final int? expiresIn;



      /// UTC RFC 3339 timestamp when `access_token` expires.
  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;



      /// Canonical active tenant account ULID (`acct` claim in the access JWT).
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



      /// Active tenant account slug (e.g. `acme`).
  @JsonKey(
    
    name: r'account_slug',
    required: false,
    includeIfNull: false,
  )


  final String? accountSlug;



      /// Canonical user ULID.
  @JsonKey(
    
    name: r'user_id',
    required: false,
    includeIfNull: false,
  )


  final String? userId;



      /// Authenticated user e-mail address.
  @JsonKey(
    
    name: r'email',
    required: false,
    includeIfNull: false,
  )


  final String? email;



      /// Optional human-readable display name.
  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'token_class',
    required: false,
    includeIfNull: false,
  )


  final TokenClass? tokenClass;



      /// Absolute ceiling timestamp after which refresh rotation stops and re-authorization is required.
  @JsonKey(
    
    name: r'max_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? maxExpiresAt;



      /// Sliding inactivity expiration timestamp.
  @JsonKey(
    
    name: r'idle_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? idleExpiresAt;



      /// True when the caller must trigger owner re-authorization (F31) before continuing privileged operations.
  @JsonKey(
    
    name: r'reauth_required',
    required: false,
    includeIfNull: false,
  )


  final bool? reauthRequired;



      /// Machine-readable reason why re-authorization is required (e.g. `token_expired`, `max_lifetime_reached`, `idle_expired`, `revoked`).
  @JsonKey(
    
    name: r'reauth_reason',
    required: false,
    includeIfNull: false,
  )


  final String? reauthReason;



      /// True when a verified Google / Gmail OIDC login JIT-provisioned a net-new user and default workspace (F32).
  @JsonKey(
    
    name: r'provisioned',
    required: false,
    includeIfNull: false,
  )


  final bool? provisioned;



      /// Optional bound device ULID for app, CLI, companion, or subagent sessions.
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Session &&
      other.sessionId == sessionId &&
      other.accessToken == accessToken &&
      other.refreshToken == refreshToken &&
      other.tokenType == tokenType &&
      other.expiresIn == expiresIn &&
      other.expiresAt == expiresAt &&
      other.accountId == accountId &&
      other.accountSlug == accountSlug &&
      other.userId == userId &&
      other.email == email &&
      other.displayName == displayName &&
      other.tokenClass == tokenClass &&
      other.maxExpiresAt == maxExpiresAt &&
      other.idleExpiresAt == idleExpiresAt &&
      other.reauthRequired == reauthRequired &&
      other.reauthReason == reauthReason &&
      other.provisioned == provisioned &&
      other.deviceId == deviceId;

    @override
    int get hashCode =>
        sessionId.hashCode +
        accessToken.hashCode +
        refreshToken.hashCode +
        tokenType.hashCode +
        expiresIn.hashCode +
        expiresAt.hashCode +
        accountId.hashCode +
        accountSlug.hashCode +
        userId.hashCode +
        email.hashCode +
        displayName.hashCode +
        tokenClass.hashCode +
        maxExpiresAt.hashCode +
        idleExpiresAt.hashCode +
        reauthRequired.hashCode +
        reauthReason.hashCode +
        provisioned.hashCode +
        deviceId.hashCode;

  factory Session.fromJson(Map<String, dynamic> json) => _$SessionFromJson(json);

  Map<String, dynamic> toJson() => _$SessionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

