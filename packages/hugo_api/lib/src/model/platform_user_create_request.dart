//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserCreateRequest {
  /// Returns a new [PlatformUserCreateRequest] instance.
  PlatformUserCreateRequest({

    required  this.email,

    required  this.displayName,

     this.membershipType,

     this.accountId,

     this.role,

     this.planId,
  });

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
    
    name: r'membership_type',
    required: false,
    includeIfNull: false,
  )


  final PlatformUserCreateRequestMembershipTypeEnum? membershipType;



      /// Target Team/Org ULID when `membership_type` is `member`.
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'role',
    required: false,
    includeIfNull: false,
  )


  final PlatformUserCreateRequestRoleEnum? role;



      /// Optional subscription plan slug for new standalone `individual` workspaces (defaults to `platform_onboarding_settings.default_signup_plan_id`, `CR-049`).
  @JsonKey(
    
    name: r'plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? planId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserCreateRequest &&
      other.email == email &&
      other.displayName == displayName &&
      other.membershipType == membershipType &&
      other.accountId == accountId &&
      other.role == role &&
      other.planId == planId;

    @override
    int get hashCode =>
        email.hashCode +
        displayName.hashCode +
        membershipType.hashCode +
        accountId.hashCode +
        role.hashCode +
        planId.hashCode;

  factory PlatformUserCreateRequest.fromJson(Map<String, dynamic> json) => _$PlatformUserCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformUserCreateRequestMembershipTypeEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const PlatformUserCreateRequestMembershipTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


enum PlatformUserCreateRequestRoleEnum {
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

const PlatformUserCreateRequestRoleEnum(this.value);

final String value;

@override
String toString() => value;
}


