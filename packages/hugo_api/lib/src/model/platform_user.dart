//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/user_membership_summary.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUser {
  /// Returns a new [PlatformUser] instance.
  PlatformUser({

    required  this.id,

    required  this.email,

    required  this.displayName,

    required  this.status,

    required  this.authType,

    required  this.membershipType,

     this.primaryAccountId,

     this.primaryAccountName,

     this.primaryAccountSlug,

     this.primaryAccountKind,

     this.primaryRole,

     this.primaryPlanId,

     this.primaryPlanName,

     this.accountBlocked,

     this.personalPlanBlocked,

     this.inviteId,

     this.invitedPlanId,

     this.invitedPlanName,

     this.invitedAt,

    required  this.memberships,

    required  this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;



  @JsonKey(
    
    name: r'auth_type',
    required: true,
    includeIfNull: false,
  )


  final String authType;



  @JsonKey(
    
    name: r'membership_type',
    required: true,
    includeIfNull: false,
  )


  final PlatformUserMembershipTypeEnum membershipType;



  @JsonKey(
    
    name: r'primary_account_id',
    required: false,
    includeIfNull: false,
  )


  final String? primaryAccountId;



  @JsonKey(
    
    name: r'primary_account_name',
    required: false,
    includeIfNull: false,
  )


  final String? primaryAccountName;



  @JsonKey(
    
    name: r'primary_account_slug',
    required: false,
    includeIfNull: false,
  )


  final String? primaryAccountSlug;



  @JsonKey(
    
    name: r'primary_account_kind',
    required: false,
    includeIfNull: false,
  )


  final PlatformUserPrimaryAccountKindEnum? primaryAccountKind;



  @JsonKey(
    
    name: r'primary_role',
    required: false,
    includeIfNull: false,
  )


  final String? primaryRole;



      /// Plan slug of the user's primary account (`CR-049`).
  @JsonKey(
    
    name: r'primary_plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? primaryPlanId;



      /// Display name of the user's primary account plan (`CR-049`).
  @JsonKey(
    
    name: r'primary_plan_name',
    required: false,
    includeIfNull: false,
  )


  final String? primaryPlanName;



      /// True when the user is blocked via user status (`status == 'blocked'`), a personal workspace on the `blocked` plan, or any shared organization workspace on the `blocked` plan (`CR-049`).
  @JsonKey(
    
    name: r'account_blocked',
    required: false,
    includeIfNull: false,
  )


  final bool? accountBlocked;



      /// True only when the user has a personal workspace whose assigned plan is the system-protected `blocked` plan (`CR-049`).
  @JsonKey(
    
    name: r'personal_plan_blocked',
    required: false,
    includeIfNull: false,
  )


  final bool? personalPlanBlocked;



      /// Pending or historical invite ULID when this user was created via platform invite (`CR-049`).
  @JsonKey(
    
    name: r'invite_id',
    required: false,
    includeIfNull: false,
  )


  final String? inviteId;



      /// Plan slug assigned to this invited user for sign-up / JIT claim (`CR-049`).
  @JsonKey(
    
    name: r'invited_plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? invitedPlanId;



      /// Display name of the plan assigned to this invited user (`CR-049`).
  @JsonKey(
    
    name: r'invited_plan_name',
    required: false,
    includeIfNull: false,
  )


  final String? invitedPlanName;



      /// Timestamp when the invite was created or last resent (`CR-049`).
  @JsonKey(
    
    name: r'invited_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? invitedAt;



  @JsonKey(
    
    name: r'memberships',
    required: true,
    includeIfNull: false,
  )


  final List<UserMembershipSummary> memberships;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUser &&
      other.id == id &&
      other.email == email &&
      other.displayName == displayName &&
      other.status == status &&
      other.authType == authType &&
      other.membershipType == membershipType &&
      other.primaryAccountId == primaryAccountId &&
      other.primaryAccountName == primaryAccountName &&
      other.primaryAccountSlug == primaryAccountSlug &&
      other.primaryAccountKind == primaryAccountKind &&
      other.primaryRole == primaryRole &&
      other.primaryPlanId == primaryPlanId &&
      other.primaryPlanName == primaryPlanName &&
      other.accountBlocked == accountBlocked &&
      other.personalPlanBlocked == personalPlanBlocked &&
      other.inviteId == inviteId &&
      other.invitedPlanId == invitedPlanId &&
      other.invitedPlanName == invitedPlanName &&
      other.invitedAt == invitedAt &&
      other.memberships == memberships &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        email.hashCode +
        displayName.hashCode +
        status.hashCode +
        authType.hashCode +
        membershipType.hashCode +
        primaryAccountId.hashCode +
        primaryAccountName.hashCode +
        primaryAccountSlug.hashCode +
        primaryAccountKind.hashCode +
        primaryRole.hashCode +
        primaryPlanId.hashCode +
        primaryPlanName.hashCode +
        accountBlocked.hashCode +
        personalPlanBlocked.hashCode +
        inviteId.hashCode +
        invitedPlanId.hashCode +
        invitedPlanName.hashCode +
        invitedAt.hashCode +
        memberships.hashCode +
        createdAt.hashCode;

  factory PlatformUser.fromJson(Map<String, dynamic> json) => _$PlatformUserFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformUserMembershipTypeEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const PlatformUserMembershipTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum PlatformUserPrimaryAccountKindEnum {
@JsonValue(r'personal')
personal(r'personal'),
@JsonValue(r'org')
org(r'org');

const PlatformUserPrimaryAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


