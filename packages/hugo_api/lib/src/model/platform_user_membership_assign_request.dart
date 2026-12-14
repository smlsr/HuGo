//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_user_membership_assign_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformUserMembershipAssignRequest {
  /// Returns a new [PlatformUserMembershipAssignRequest] instance.
  PlatformUserMembershipAssignRequest({

    required  this.membershipType,

     this.accountId,

     this.role,
  });

  @JsonKey(
    
    name: r'membership_type',
    required: true,
    includeIfNull: false,
  )


  final PlatformUserMembershipAssignRequestMembershipTypeEnum membershipType;



      /// Target Team/Org ULID required when `membership_type` is `member`.
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



      /// Org role to assign when `membership_type` is `member` (defaults to `member`).
  @JsonKey(
    
    name: r'role',
    required: false,
    includeIfNull: false,
  )


  final PlatformUserMembershipAssignRequestRoleEnum? role;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformUserMembershipAssignRequest &&
      other.membershipType == membershipType &&
      other.accountId == accountId &&
      other.role == role;

    @override
    int get hashCode =>
        membershipType.hashCode +
        accountId.hashCode +
        role.hashCode;

  factory PlatformUserMembershipAssignRequest.fromJson(Map<String, dynamic> json) => _$PlatformUserMembershipAssignRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformUserMembershipAssignRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformUserMembershipAssignRequestMembershipTypeEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const PlatformUserMembershipAssignRequestMembershipTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


/// Org role to assign when `membership_type` is `member` (defaults to `member`).
enum PlatformUserMembershipAssignRequestRoleEnum {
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

const PlatformUserMembershipAssignRequestRoleEnum(this.value);

final String value;

@override
String toString() => value;
}


