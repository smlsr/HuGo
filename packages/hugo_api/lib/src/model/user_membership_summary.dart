//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'user_membership_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UserMembershipSummary {
  /// Returns a new [UserMembershipSummary] instance.
  UserMembershipSummary({

    required  this.accountId,

    required  this.accountName,

    required  this.accountSlug,

    required  this.accountKind,

    required  this.membershipType,

    required  this.role,
  });

  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



  @JsonKey(
    
    name: r'account_name',
    required: true,
    includeIfNull: false,
  )


  final String accountName;



  @JsonKey(
    
    name: r'account_slug',
    required: true,
    includeIfNull: false,
  )


  final String accountSlug;



  @JsonKey(
    
    name: r'account_kind',
    required: true,
    includeIfNull: false,
  )


  final UserMembershipSummaryAccountKindEnum accountKind;



  @JsonKey(
    
    name: r'membership_type',
    required: true,
    includeIfNull: false,
  )


  final UserMembershipSummaryMembershipTypeEnum membershipType;



  @JsonKey(
    
    name: r'role',
    required: true,
    includeIfNull: false,
  )


  final String role;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UserMembershipSummary &&
      other.accountId == accountId &&
      other.accountName == accountName &&
      other.accountSlug == accountSlug &&
      other.accountKind == accountKind &&
      other.membershipType == membershipType &&
      other.role == role;

    @override
    int get hashCode =>
        accountId.hashCode +
        accountName.hashCode +
        accountSlug.hashCode +
        accountKind.hashCode +
        membershipType.hashCode +
        role.hashCode;

  factory UserMembershipSummary.fromJson(Map<String, dynamic> json) => _$UserMembershipSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$UserMembershipSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum UserMembershipSummaryAccountKindEnum {
@JsonValue(r'personal')
personal(r'personal'),
@JsonValue(r'org')
org(r'org');

const UserMembershipSummaryAccountKindEnum(this.value);

final String value;

@override
String toString() => value;
}


enum UserMembershipSummaryMembershipTypeEnum {
@JsonValue(r'individual')
individual(r'individual'),
@JsonValue(r'member')
member(r'member');

const UserMembershipSummaryMembershipTypeEnum(this.value);

final String value;

@override
String toString() => value;
}


