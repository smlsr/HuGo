//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/user_membership_summary.dart';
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

     this.accountKind,

     this.membershipType,

     this.orgId,

     this.orgName,

     this.orgSlug,

     this.orgRole,

     this.memberships,

     this.planId,

     this.planName,

     this.accountBlocked,

     this.hasPassword,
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



      /// Active account kind (`personal` standalone workspace vs `org` shared Team/Org).
  @JsonKey(
    
    name: r'account_kind',
    required: false,
    includeIfNull: false,
  )


  final MeAccountKindEnum? accountKind;



      /// Explicit tenancy classification (`individual` standalone user vs `member` belonging to a shared Team/Org).
  @JsonKey(
    
    name: r'membership_type',
    required: false,
    includeIfNull: false,
  )


  final MeMembershipTypeEnum? membershipType;



      /// Active Team/Org ULID when `membership_type` is `member`.
  @JsonKey(
    
    name: r'org_id',
    required: false,
    includeIfNull: false,
  )


  final String? orgId;



      /// Active Team/Org display name when `membership_type` is `member`.
  @JsonKey(
    
    name: r'org_name',
    required: false,
    includeIfNull: false,
  )


  final String? orgName;



      /// Active Team/Org slug when `membership_type` is `member`.
  @JsonKey(
    
    name: r'org_slug',
    required: false,
    includeIfNull: false,
  )


  final String? orgSlug;



      /// Caller's canonical role in the active Team/Org (`owner`, `admin`, `member`, `viewer`, `approver`).
  @JsonKey(
    
    name: r'org_role',
    required: false,
    includeIfNull: false,
  )


  final String? orgRole;



      /// All accounts (personal and shared Teams/Orgs) the authenticated user belongs to.
  @JsonKey(
    
    name: r'memberships',
    required: false,
    includeIfNull: false,
  )


  final List<UserMembershipSummary>? memberships;



      /// Active tenant account subscription plan identifier (e.g. `free`, `pro`, `team`, `blocked`; `CR-049`).
  @JsonKey(
    
    name: r'plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? planId;



      /// Active tenant account subscription plan display name (`CR-049`).
  @JsonKey(
    
    name: r'plan_name',
    required: false,
    includeIfNull: false,
  )


  final String? planName;



      /// True when the active account is on the `blocked` (`Blocked / Deactivated`) plan and compute/inference/mutations are disabled (`CR-049`).
  @JsonKey(
    
    name: r'account_blocked',
    required: false,
    includeIfNull: false,
  )


  final bool? accountBlocked;



      /// True when the authenticated user has a local Argon2id password credential configured; never exposes hashes (`CR-049`).
  @JsonKey(
    
    name: r'has_password',
    required: false,
    includeIfNull: false,
  )


  final bool? hasPassword;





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
      other.sessionId == sessionId &&
      other.accountKind == accountKind &&
      other.membershipType == membershipType &&
      other.orgId == orgId &&
      other.orgName == orgName &&
      other.orgSlug == orgSlug &&
      other.orgRole == orgRole &&
      other.memberships == memberships &&
      other.planId == planId &&
      other.planName == planName &&
      other.accountBlocked == accountBlocked &&
      other.hasPassword == hasPassword;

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
        sessionId.hashCode +
        accountKind.hashCode +
        membershipType.hashCode +
        orgId.hashCode +
        orgName.hashCode +
        orgSlug.hashCode +
        orgRole.hashCode +
        memberships.hashCode +
        planId.hashCode +
        planName.hashCode +
        accountBlocked.hashCode +
        hasPassword.hashCode;

  factory Me.fromJson(Map<String, dynamic> json) => _$MeFromJson(json);

  Map<String, dynamic> toJson() => _$MeToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Active account kind (`personal` standalone workspace vs `org` shared Team/Org).
enum MeAccountKindEnum {
@JsonValue(r'personal')
personal(r'personal'),
@JsonValue(r'org')
org(r'org');

const MeAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


/// Explicit tenancy classification (`individual` standalone user vs `member` belonging to a shared Team/Org).
enum MeMembershipTypeEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const MeMembershipTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


