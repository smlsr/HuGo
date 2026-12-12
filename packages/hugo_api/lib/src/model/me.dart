//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'me.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Me {
  /// Returns a new [Me] instance.
  Me({

    required  this.id,

    required  this.userId,

    required  this.sub,

    required  this.email,

     this.displayName,

     this.name,

    required  this.accountId,

     this.accountSlug,

    required  this.acct,

    required  this.domain,

     this.sessionId,
  });

      /// Canonical user ULID (or subject identifier when unresolved).
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Canonical user ULID.
  @JsonKey(
    
    name: r'user_id',
    required: true,
    includeIfNull: false,
  )


  final String userId;



      /// Casbin subject (`user:<user_id>`).
  @JsonKey(
    
    name: r'sub',
    required: true,
    includeIfNull: false,
  )


  final String sub;



      /// Authenticated caller e-mail address.
  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



      /// Optional human-readable display name.
  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



      /// Optional human-readable display name alias for web clients.
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Canonical active tenant account ULID.
  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



      /// Active tenant account slug (e.g. `acme`).
  @JsonKey(
    
    name: r'account_slug',
    required: false,
    includeIfNull: false,
  )


  final String? accountSlug;



      /// Active tenant account ULID alias matching JWT `acct` claim.
  @JsonKey(
    
    name: r'acct',
    required: true,
    includeIfNull: false,
  )


  final String acct;



      /// Casbin tenant domain (`acct:<account_id>` or `*`).
  @JsonKey(
    
    name: r'domain',
    required: true,
    includeIfNull: false,
  )


  final String domain;



      /// Active session identifier (`sid`), when present.
  @JsonKey(
    
    name: r'session_id',
    required: false,
    includeIfNull: false,
  )


  final String? sessionId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Me &&
      other.id == id &&
      other.userId == userId &&
      other.sub == sub &&
      other.email == email &&
      other.displayName == displayName &&
      other.name == name &&
      other.accountId == accountId &&
      other.accountSlug == accountSlug &&
      other.acct == acct &&
      other.domain == domain &&
      other.sessionId == sessionId;

    @override
    int get hashCode =>
        id.hashCode +
        userId.hashCode +
        sub.hashCode +
        email.hashCode +
        displayName.hashCode +
        name.hashCode +
        accountId.hashCode +
        accountSlug.hashCode +
        acct.hashCode +
        domain.hashCode +
        sessionId.hashCode;

  factory Me.fromJson(Map<String, dynamic> json) => _$MeFromJson(json);

  Map<String, dynamic> toJson() => _$MeToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

