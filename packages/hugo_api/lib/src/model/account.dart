//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'account.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Account {
  /// Returns a new [Account] instance.
  Account({

     this.id,

     this.name,

     this.slug,

     this.planId,

     this.kind,

     this.membershipType,

     this.memberCount,

     this.botCount,

     this.ruleCount,

     this.userId,

     this.membershipId,

     this.email,

     this.displayName,

     this.role,

     this.roles,

     this.status,

     this.authType,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'slug',
    required: false,
    includeIfNull: false,
  )


  final String? slug;



  @JsonKey(
    
    name: r'plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? planId;



      /// Account tenancy kind (`personal` individual workspace vs `org` shared Team/Org).
  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final AccountKindEnum? kind;



      /// Explicit user classification (`individual` vs `member` of a shared Team/Org).
  @JsonKey(
    
    name: r'membership_type',
    required: false,
    includeIfNull: false,
  )


  final AccountMembershipTypeEnum? membershipType;



      /// Total active/invited members in the account when summarized.
          // minimum: 0
  @JsonKey(
    
    name: r'member_count',
    required: false,
    includeIfNull: false,
  )


  final int? memberCount;



      /// Total bots belonging to the account when summarized.
          // minimum: 0
  @JsonKey(
    
    name: r'bot_count',
    required: false,
    includeIfNull: false,
  )


  final int? botCount;



      /// Total active policy/approval rules belonging to the account when summarized.
          // minimum: 0
  @JsonKey(
    
    name: r'rule_count',
    required: false,
    includeIfNull: false,
  )


  final int? ruleCount;



  @JsonKey(
    
    name: r'user_id',
    required: false,
    includeIfNull: false,
  )


  final String? userId;



  @JsonKey(
    
    name: r'membership_id',
    required: false,
    includeIfNull: false,
  )


  final String? membershipId;



  @JsonKey(
    
    name: r'email',
    required: false,
    includeIfNull: false,
  )


  final String? email;



  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'role',
    required: false,
    includeIfNull: false,
  )


  final AccountRoleEnum? role;



  @JsonKey(
    
    name: r'roles',
    required: false,
    includeIfNull: false,
  )


  final List<AccountRolesEnum>? roles;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final AccountStatusEnum? status;



  @JsonKey(
    
    name: r'auth_type',
    required: false,
    includeIfNull: false,
  )


  final AccountAuthTypeEnum? authType;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Account &&
      other.id == id &&
      other.name == name &&
      other.slug == slug &&
      other.planId == planId &&
      other.kind == kind &&
      other.membershipType == membershipType &&
      other.memberCount == memberCount &&
      other.botCount == botCount &&
      other.ruleCount == ruleCount &&
      other.userId == userId &&
      other.membershipId == membershipId &&
      other.email == email &&
      other.displayName == displayName &&
      other.role == role &&
      other.roles == roles &&
      other.status == status &&
      other.authType == authType &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        slug.hashCode +
        planId.hashCode +
        kind.hashCode +
        membershipType.hashCode +
        memberCount.hashCode +
        botCount.hashCode +
        ruleCount.hashCode +
        userId.hashCode +
        membershipId.hashCode +
        email.hashCode +
        displayName.hashCode +
        role.hashCode +
        roles.hashCode +
        status.hashCode +
        authType.hashCode +
        createdAt.hashCode;

  factory Account.fromJson(Map<String, dynamic> json) => _$AccountFromJson(json);

  Map<String, dynamic> toJson() => _$AccountToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Account tenancy kind (`personal` individual workspace vs `org` shared Team/Org).
enum AccountKindEnum {
@JsonValue(r'personal')
personal(r'personal'),
@JsonValue(r'org')
org(r'org');

const AccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


/// Explicit user classification (`individual` vs `member` of a shared Team/Org).
enum AccountMembershipTypeEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const AccountMembershipTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AccountRoleEnum {
@JsonValue(r'owner')
owner(r'owner'),
@JsonValue(r'admin')
admin(r'admin'),
@JsonValue(r'member')
member(r'member'),
@JsonValue(r'viewer')
viewer(r'viewer'),
@JsonValue(r'approver')
approver(r'approver');

const AccountRoleEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AccountRolesEnum {
@JsonValue(r'owner')
owner(r'owner'),
@JsonValue(r'admin')
admin(r'admin'),
@JsonValue(r'member')
member(r'member'),
@JsonValue(r'viewer')
viewer(r'viewer'),
@JsonValue(r'approver')
approver(r'approver');

const AccountRolesEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AccountStatusEnum {
@JsonValue(r'active')
active(r'active'),
@JsonValue(r'invited')
invited(r'invited'),
@JsonValue(r'disabled')
disabled(r'disabled');

const AccountStatusEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AccountAuthTypeEnum {
@JsonValue(r'local')
local(r'local'),
@JsonValue(r'oidc')
oidc(r'oidc'),
@JsonValue(r'scim')
scim(r'scim');

const AccountAuthTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


